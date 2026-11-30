package proxy

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/proxy/rpc1/rpc1device"
	"github.com/zmerlynn/seestar-wormhole/internal/testlog"
)

// fakeDevice is a 10.03 imager control port from the spec, not from the
// proxy: R10's resets, R11's reply with R32's msg_fmt, and R33-R35's gate,
// which closes the connection on any plaintext request outside R34's list
// and on any record that fails, including a sequence that did not increase.
// Its cryptography is rpc1device's.
type fakeDevice struct {
	t        *testing.T
	listener net.Listener
	wrapTo   *rsa.PublicKey
	msgFmt   string // "" leaves the member out, as 9.75 does
	gate     bool   // false for the ports R33 never gates

	mu       sync.Mutex
	received []fakeReceived // every dispatched request, in order
	raw      []string       // every line read, without its line break
	closes   []string       // why the device closed a connection
	sessions []string       // session identifiers handed out
}

type fakeReceived struct {
	conn      int
	method    string
	encrypted bool
	seq       uint64
	session   string
}

func appPublicKey(t *testing.T) *rsa.PublicKey {
	t.Helper()
	b, err := os.ReadFile("rpc1/app_key.pem")
	if err != nil {
		t.Fatal(err)
	}
	public, err := rpc1device.PublicKey(b)
	if err != nil {
		t.Fatal(err)
	}
	return public
}

func newFakeDevice(t *testing.T, msgFmt string) *fakeDevice {
	d := &fakeDevice{t: t, listener: listen(t), wrapTo: appPublicKey(t), msgFmt: msgFmt, gate: true}
	t.Cleanup(func() { d.listener.Close() })
	return d
}

func (d *fakeDevice) serve() {
	go func() {
		for n := 0; ; n++ {
			c, err := d.listener.Accept()
			if err != nil {
				return
			}
			go d.conn(n, c)
		}
	}()
}

func (d *fakeDevice) note(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

func (d *fakeDevice) snapshot() ([]fakeReceived, []string, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]fakeReceived(nil), d.received...), append([]string(nil), d.raw...), append([]string(nil), d.closes...)
}

// The four plaintext methods beyond the handshake that R34 still accepts.
var fakeUnprotected = map[string]bool{"get_verify_str": true, "verify_client": true, "pi_set_ap": true, "pi_get_ap": true, "pi_station_set": true, "test_connection": true}

func (d *fakeDevice) conn(n int, c net.Conn) {
	defer c.Close()
	r := bufio.NewReaderSize(c, 64<<10)
	var challenge string
	var keys *rpc1device.Keys
	var session string
	gated := false
	var lastIn, out uint64
	nonces := map[string]bool{}
	closeFor := func(reason string) { d.note(func() { d.closes = append(d.closes, reason) }) }
	send := func(message string) bool {
		line := message + "\r\n"
		if gated {
			out++
			line = keys.ToClient(out, message)
		}
		_, err := io.WriteString(c, line)
		return err == nil
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		d.note(func() { d.raw = append(d.raw, line) })
		received := fakeReceived{conn: n, session: session}
		message := line
		if strings.HasPrefix(line, "rpc1:") && gated {
			got, err := keys.Open(line)
			switch {
			case err != nil:
				closeFor(err.Error())
				return
			case got.Seq <= lastIn:
				closeFor("replay")
				return
			case nonces[got.Nonce]:
				closeFor("nonce reused")
				return
			}
			lastIn, nonces[got.Nonce] = got.Seq, true
			message, received.encrypted, received.seq = got.Message, true, got.Seq
		}
		var request struct {
			ID     jsontext.Value `json:"id"`
			Method string         `json:"method"`
		}
		if json.Unmarshal([]byte(message), &request) != nil {
			if gated {
				closeFor("undecodable")
				return
			}
			continue
		}
		if gated && !received.encrypted && !fakeUnprotected[request.Method] {
			closeFor("plaintext " + request.Method)
			return
		}
		received.method = request.Method
		d.note(func() { d.received = append(d.received, received) })
		id := string(request.ID)
		if id == "" {
			id = "null"
		}
		reply := func(result string) string {
			return fmt.Sprintf(`{"jsonrpc":"2.0","Timestamp":"1.000000001","method":%q,"result":%s,"code":0,"id":%s}`, request.Method, result, id)
		}
		switch request.Method {
		case "get_verify_str":
			gated, keys = false, nil
			b := make([]byte, 24)
			rand.Read(b)
			challenge = base64.StdEncoding.EncodeToString(b)
			if !send(reply(fmt.Sprintf(`{"str":%q}`, challenge))) {
				return
			}
		case "verify_client":
			gated, keys = false, nil
			secret := make([]byte, 48)
			rand.Read(secret)
			data, err := rpc1device.Wrap(d.wrapTo, secret, challenge)
			if err != nil {
				d.t.Error(err)
				return
			}
			envelope := fmt.Sprintf(`"version":1,"wrap":"RSA-OAEP-SHA256","kdf":"HKDF-SHA256","cipher":"AES-128-GCM","data":%q`, data)
			if d.msgFmt != "" {
				envelope += fmt.Sprintf(`,"msg_fmt":%q`, d.msgFmt)
			}
			if !send(reply(`{"key_envelope":{` + envelope + `}}`)) {
				return
			}
			keys, lastIn, out = rpc1device.Derive(secret), 0, 0
			session = string(secret[:16])
			d.note(func() { d.sessions = append(d.sessions, session) })
			gated = d.gate && d.msgFmt == "rpc1"
		case "big_reply":
			if !send(reply(fmt.Sprintf(`{"blob":%q}`, strings.Repeat("b", 1<<20)))) {
				return
			}
		case "emit_events":
			if !send(`{"Event":"PiStatus","Timestamp":"2.000000001","temp":20.5}`) {
				return
			}
			if _, err := io.WriteString(c, `{"Event":"PiStatus","Timestamp":"2.000000002","battery_temp":25}`+"\r\n"); err != nil {
				return
			}
			if !send(reply("0")) {
				return
			}
		case "corrupt_reply":
			out++
			bad := []byte(keys.ToClient(out, reply("0")))
			bad[len(bad)-4] ^= 1 // inside the tag's base64
			c.Write(bad)
		default:
			if !send(reply(fmt.Sprintf(`{"echo":%q}`, request.Method))) {
				return
			}
		}
	}
}

type controlClient struct {
	t *testing.T
	c *net.TCPConn
	r *bufio.Reader
	n int
}

func (c *controlClient) send(method string) {
	c.t.Helper()
	c.n++
	c.write(fmt.Sprintf(`{"id":%d,"method":%q}`, c.n, method))
}

func (c *controlClient) write(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.c, line+"\r\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *controlClient) read() string {
	c.t.Helper()
	line, err := c.r.ReadString('\n')
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	if !strings.HasSuffix(line, "\r\n") {
		c.t.Fatalf("reply without CRLF: %q", line)
	}
	return strings.TrimSuffix(line, "\r\n")
}

func (c *controlClient) call(method string) string {
	c.t.Helper()
	c.send(method)
	return c.read()
}

// handshake runs get_verify_str and verify_client, and returns the
// verify_client reply as the client saw it.
func (c *controlClient) handshake() string {
	c.t.Helper()
	if reply := c.call("get_verify_str"); !strings.Contains(reply, `"str":`) {
		c.t.Fatalf("get_verify_str reply %s", reply)
	}
	c.n++
	c.write(fmt.Sprintf(`{"id":%d,"method":"verify_client","params":{"sign":"synthetic","data":"synthetic"}}`, c.n))
	return c.read()
}

func startControlProxy(t *testing.T, d *fakeDevice, port uint16, logger *slog.Logger) func() *controlClient {
	d.serve()
	local := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, loopbackDialer{d.listener.Addr().String()}, []Forward{{Listener: local, Port: port}}, 8, logger)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return func() *controlClient {
		c := dial(t, local)
		t.Cleanup(func() { c.Close() })
		return &controlClient{t: t, c: c, r: bufio.NewReaderSize(c, 4<<20)}
	}
}

// logged reports whether one log line holds every part.
func logged(logs string, parts ...string) bool {
	for _, line := range strings.Split(logs, "\n") {
		found := true
		for _, part := range parts {
			found = found && strings.Contains(line, part)
		}
		if found {
			return true
		}
	}
	return false
}

func expectEcho(t *testing.T, reply, method string) {
	t.Helper()
	if !strings.Contains(reply, fmt.Sprintf(`"result":{"echo":%q}`, method)) {
		t.Fatalf("%s reply %s", method, reply)
	}
}

func TestRPC1ClientSeesPlaintext(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	var logs testlog.Buffer
	client := startControlProxy(t, d, 4700, slog.New(slog.NewJSONHandler(&logs, nil)))()
	verify := client.handshake()
	if strings.Contains(verify, "msg_fmt") || !strings.Contains(verify, `"key_envelope":{"version":1,"wrap":"RSA-OAEP-SHA256","kdf":"HKDF-SHA256","cipher":"AES-128-GCM","data":"`) || !strings.HasSuffix(verify, `"}},"code":0,"id":2}`) {
		t.Fatalf("verify_client reply %s", verify)
	}
	// The app's next request follows the reply at once; it must be encrypted.
	client.send("get_device_state")
	expectEcho(t, client.read(), "get_device_state")
	expectEcho(t, client.call("iscope_get_app_state"), "iscope_get_app_state")
	expectEcho(t, client.call("test_connection"), "test_connection")
	received, _, closes := d.snapshot()
	if len(closes) != 0 {
		t.Fatalf("device closed: %v", closes)
	}
	want := []fakeReceived{{method: "get_verify_str"}, {method: "verify_client"}, {method: "get_device_state", encrypted: true, seq: 1}, {method: "iscope_get_app_state", encrypted: true, seq: 2}, {method: "test_connection"}}
	for i := range want {
		want[i].session = received[i].session
	}
	if fmt.Sprint(received) != fmt.Sprint(want) {
		t.Fatalf("device received %+v", received)
	}
	if !strings.Contains(logs.String(), `"msg":"rpc1_ready"`) {
		t.Fatalf("logs: %s", logs.String())
	}
}

func TestRPC1VerifyReplyKeepsOtherBytes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`{"result":{"key_envelope":{"version":1,"data":"x","msg_fmt":"rpc1"}},"code":0}`, `{"result":{"key_envelope":{"version":1,"data":"x"}},"code":0}`},
		{`{"result":{"key_envelope":{"msg_fmt":"rpc1", "version":1}}}`, `{"result":{"key_envelope":{ "version":1}}}`},
		{`{"result":{"key_envelope":{ "msg_fmt" : "rpc1" }}}`, `{"result":{"key_envelope":{  }}}`},
		{`{"msg_fmt":"top","result":{"msg_fmt":"r","key_envelope":{"a":{"msg_fmt":"n"}, "msg_fmt":"rpc1"}}}`, `{"msg_fmt":"top","result":{"msg_fmt":"r","key_envelope":{"a":{"msg_fmt":"n"}}}}`},
		{`{"result":{"key_envelope":{"version":1}}}`, ""},
		{`{"result":[{"key_envelope":{"msg_fmt":"rpc1"}}]}`, ""},
	} {
		if got := string(withoutMsgFmt([]byte(tc.in))); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestRPC1SiteProtectionBeforeEncryption(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	client := startControlProxy(t, d, 4700, nil)()
	client.handshake()
	expectEcho(t, client.call("get_device_state"), "get_device_state")
	for _, method := range []string{"set_user_location", "pi_set_time", "scope_set_location", "scope_set_time"} {
		reply := client.call(method)
		if want := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":-32602,"message":"site_protected"}}`, client.n); reply != want {
			t.Fatalf("%s: %s", method, reply)
		}
		expectEcho(t, client.call("get_setting"), "get_setting")
	}
	received, _, closes := d.snapshot()
	if len(closes) != 0 {
		t.Fatalf("device closed: %v", closes)
	}
	var seqs []uint64
	for _, r := range received[2:] {
		if r.method != "get_device_state" && r.method != "get_setting" || !r.encrypted {
			t.Fatalf("device received %+v", r)
		}
		seqs = append(seqs, r.seq)
	}
	if fmt.Sprint(seqs) != "[1 2 3 4 5]" {
		t.Fatalf("sequences %v", seqs)
	}
}

func TestRPC1Reverification(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	client := startControlProxy(t, d, 4700, nil)()
	client.handshake()
	expectEcho(t, client.call("get_device_state"), "get_device_state")
	expectEcho(t, client.call("get_setting"), "get_setting")
	// Between the resets the connection is unverified and plaintext.
	if reply := client.call("get_verify_str"); !strings.Contains(reply, `"str":`) {
		t.Fatal(reply)
	}
	expectEcho(t, client.call("get_time"), "get_time")
	client.handshake()
	expectEcho(t, client.call("get_device_state"), "get_device_state")
	received, _, closes := d.snapshot()
	if len(closes) != 0 {
		t.Fatalf("device closed: %v", closes)
	}
	last := received[len(received)-1]
	if !last.encrypted || last.seq != 1 || last.session == received[2].session || received[5].method != "get_time" || received[5].encrypted {
		t.Fatalf("device received %+v", received)
	}
}

func TestRPC1ParallelConnections(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	connect := startControlProxy(t, d, 4700, nil)
	a, b := connect(), connect()
	a.handshake()
	b.handshake()
	for i := 0; i < 3; i++ {
		expectEcho(t, a.call("get_device_state"), "get_device_state")
		expectEcho(t, b.call("get_setting"), "get_setting")
	}
	received, _, closes := d.snapshot()
	var sessions []string
	d.note(func() { sessions = append(sessions, d.sessions...) })
	if len(closes) != 0 || len(sessions) != 2 || sessions[0] == sessions[1] {
		t.Fatalf("closes %v sessions %d", closes, len(sessions))
	}
	seqs := map[int][]uint64{}
	for _, r := range received {
		if r.encrypted {
			seqs[r.conn] = append(seqs[r.conn], r.seq)
		}
	}
	if fmt.Sprint(seqs[0]) != "[1 2 3]" || fmt.Sprint(seqs[1]) != "[1 2 3]" {
		t.Fatalf("sequences %v", seqs)
	}
}

func TestRPC1DeviceEvents(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	client := startControlProxy(t, d, 4700, nil)()
	client.handshake()
	client.send("emit_events")
	for _, want := range []string{
		`{"Event":"PiStatus","Timestamp":"2.000000001","temp":20.5}`,
		`{"Event":"PiStatus","Timestamp":"2.000000002","battery_temp":25}`,
	} {
		if got := client.read(); got != want {
			t.Fatalf("event %s, want %s", got, want)
		}
	}
	if reply := client.read(); !strings.Contains(reply, `"method":"emit_events","result":0`) {
		t.Fatal(reply)
	}
}

func TestRPC1LargeReply(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	client := startControlProxy(t, d, 4700, nil)()
	client.handshake()
	reply := client.call("big_reply")
	if !strings.Contains(reply, `{"blob":"`+strings.Repeat("b", 1<<20)+`"}`) {
		t.Fatalf("large reply of %d bytes", len(reply))
	}
	expectEcho(t, client.call("get_device_state"), "get_device_state")
}

func TestRPC1CorruptRecordCloses(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	var logs testlog.Buffer
	client := startControlProxy(t, d, 4700, slog.New(slog.NewJSONHandler(&logs, nil)))()
	client.handshake()
	client.send("corrupt_reply")
	if line, err := client.r.ReadString('\n'); err == nil {
		t.Fatalf("forwarded %q", line)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(logs.String(), `"msg":"channel_close"`) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !logged(logs.String(), `"level":"WARN","msg":"rpc1_record_rejected"`, `"reason":"rpc1: authentication failed"`) {
		t.Fatalf("logs: %s", logs.String())
	}
}

func TestRPC1UnwrapFailureStaysUngated(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	stranger, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	d.wrapTo = &stranger.PublicKey
	var logs testlog.Buffer
	client := startControlProxy(t, d, 4700, slog.New(slog.NewJSONHandler(&logs, nil)))()
	verify := client.handshake()
	_, raw, _ := d.snapshot()
	if !strings.Contains(verify, `"msg_fmt":"rpc1"`) {
		t.Fatalf("verify_client reply changed: %s", verify)
	}
	// The app would now send records, which site inspection cannot read.
	client.write(`rpc1:AAAA`)
	if reply := client.read(); reply != `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"request rejected by site protection"}}` {
		t.Fatal(reply)
	}
	if _, after, _ := d.snapshot(); len(after) != len(raw) {
		t.Fatalf("device received %q", after[len(raw):])
	}
	if !logged(logs.String(), `"level":"ERROR","msg":"rpc1_unavailable"`, `"reason":"unwrap_failed"`) {
		t.Fatalf("logs: %s", logs.String())
	}
}

// Without msg_fmt "rpc1", or on a port R33 never gates, bytes pass unchanged
// both ways.
func TestRPC1UngatedBytesUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name   string
		port   uint16
		msgFmt string
	}{{"9.75", 4700, ""}, {"enc1", 4700, "enc1"}, {"none", 4700, "none"}, {"4701", 4701, "rpc1"}, {"4400", 4400, "rpc1"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newFakeDevice(t, tc.msgFmt)
			d.gate = tc.port == 4700
			client := startControlProxy(t, d, tc.port, nil)()
			sent := []string{
				`{"id":1,"method":"get_verify_str"}`,
				`{"id":2,"method":"verify_client","params":{"sign":"s","data":"d"}}`,
				`{"id":3,"method":"get_device_state"}`,
				`{"id": 4 ,"method":"emit_events"}`,
			}
			var replies []string
			for _, line := range sent[:3] {
				client.write(line)
				replies = append(replies, client.read())
			}
			client.write(sent[3])
			for range 3 {
				replies = append(replies, client.read())
			}
			_, raw, closes := d.snapshot()
			if fmt.Sprint(raw) != fmt.Sprint(sent) || len(closes) != 0 {
				t.Fatalf("device read %q, closes %v", raw, closes)
			}
			if !strings.Contains(replies[1], `"cipher":"AES-128-GCM","data":"`) || (tc.msgFmt != "") != strings.Contains(replies[1], `"msg_fmt":"`+tc.msgFmt+`"`) {
				t.Fatalf("verify_client reply %s", replies[1])
			}
			expectEcho(t, replies[2], "get_device_state")
		})
	}
}
