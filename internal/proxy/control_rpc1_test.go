package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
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
	sent     []string       // every line written, without its line break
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
	write := func(line string) bool {
		d.note(func() { d.sent = append(d.sent, line) })
		_, err := io.WriteString(c, line+"\r\n")
		return err == nil
	}
	plain := false // armed or not, replies to the spec's six exceptions are plaintext
	send := func(message string) bool {
		if !gated || plain {
			return write(message)
		}
		out++
		return write(strings.TrimSuffix(keys.ToClient(out, message), "\r\n"))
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
			Params jsontext.Value `json:"params"`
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
		plain = fakeUnprotected[request.Method]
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
			if !fakeVerifyTyped(request.Params) {
				// R10: refused before the session is touched.
				if !send(fmt.Sprintf(`{"jsonrpc":"2.0","Timestamp":"1.000000001","method":"verify_client","error":"expected string param","code":105,"id":%s}`, id)) {
					return
				}
				continue
			}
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
			if !write(`{"Event":"PiStatus","Timestamp":"2.000000002","battery_temp":25}`) {
				return
			}
			if !send(reply("0")) {
				return
			}
		case "corrupt_reply":
			out++
			record, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(keys.ToClient(out, reply("0")), "rpc1:"), "\r\n"))
			record[len(record)-1] ^= 1 // the tag's last byte
			write("rpc1:" + base64.StdEncoding.EncodeToString(record))
		default:
			if !send(reply(fmt.Sprintf(`{"echo":%q}`, request.Method))) {
				return
			}
		}
	}
}

// fakeVerifyTyped is the device's type check on verify_client: sign and data,
// by name or by position, are strings where present.
func fakeVerifyTyped(params jsontext.Value) bool {
	var named map[string]any
	var positional []any
	var values []any
	if json.Unmarshal(params, &named) == nil {
		values = []any{named["sign"], named["data"]}
		for i, key := range []string{"sign", "data"} {
			if _, ok := named[key]; !ok {
				values[i] = ""
			}
		}
	} else if json.Unmarshal(params, &positional) == nil {
		values = positional[:min(2, len(positional))]
	}
	for _, value := range values {
		if _, ok := value.(string); !ok {
			return false
		}
	}
	return true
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

// gateHarness drives one controlGate as its two workers would, without
// sockets, so a test chooses the order requests and replies cross.
type gateHarness struct {
	t   *testing.T
	g   *controlGate
	out bytes.Buffer
}

const harnessChallenge = "c3ludGhldGljLWNoYWxsZW5nZS0wMDAx"

func newGateHarness(t *testing.T) *gateHarness {
	return &gateHarness{t: t, g: newControlGate(nil)}
}

// send forwards one client request and returns what reached the device.
func (h *gateHarness) send(request string) string {
	h.t.Helper()
	h.out.Reset()
	if _, err := (controlRequestWriter{h.g, &h.out}).Write([]byte(request + "\r\n")); err != nil {
		h.t.Fatal(err)
	}
	return h.out.String()
}

// receive passes one device line and returns what reaches the client.
func (h *gateHarness) receive(line string) string {
	h.t.Helper()
	got, err := h.g.deviceLine([]byte(strings.TrimSuffix(line, "\r\n") + "\r\n"))
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.TrimSuffix(string(got), "\r\n")
}

func harnessSecret(seed byte) []byte {
	secret := make([]byte, 48)
	for i := range secret {
		secret[i] = seed + byte(i)
	}
	return secret
}

// verifyReply is the device's successful verify_client reply for id, with
// secret wrapped to the challenge.
func (h *gateHarness) verifyReply(id int, secret []byte) string {
	h.t.Helper()
	data, err := rpc1device.Wrap(appPublicKey(h.t), secret, harnessChallenge)
	if err != nil {
		h.t.Fatal(err)
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"verify_client","result":{"key_envelope":{"version":1,"wrap":"RSA-OAEP-SHA256","kdf":"HKDF-SHA256","cipher":"AES-128-GCM","data":%q,"msg_fmt":"rpc1"}},"code":0,"id":%d}`, data, id)
}

func (h *gateHarness) challenge(id int) {
	h.t.Helper()
	h.send(fmt.Sprintf(`{"id":%d,"method":"get_verify_str"}`, id))
	h.receive(fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":%d}`, harnessChallenge, id))
}

func verifyRequest(id int) string {
	return fmt.Sprintf(`{"id":%d,"method":"verify_client","params":{"sign":"s","data":%q}}`, id, harnessChallenge)
}

// verified completes the handshake with secret and returns the reply.
func (h *gateHarness) verified(secret []byte) string {
	h.t.Helper()
	h.challenge(1)
	h.send(verifyRequest(2))
	reply := h.verifyReply(2, secret)
	if got := h.receive(reply); strings.Contains(got, "msg_fmt") {
		h.t.Fatalf("no session: %s", got)
	}
	return reply
}

// opened decodes a client record the way the device would.
func opened(t *testing.T, secret []byte, line string) rpc1device.Received {
	t.Helper()
	got, err := rpc1device.Derive(secret).Open(strings.TrimSuffix(line, "\r\n"))
	if err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	return got
}

const harnessRequest = `{"id":9,"method":"get_device_state"}`

// A verify_client reply that arrives after the client already sent a newer
// reset must not install its keys: the device has dropped that session.
func TestRPC1ResetDominatesOlderVerifyReply(t *testing.T) {
	for _, reset := range []string{`{"id":3,"method":"get_verify_str"}`, verifyRequest(3)} {
		h := newGateHarness(t)
		h.challenge(1)
		h.send(verifyRequest(2))
		reply := h.verifyReply(2, harnessSecret(0))
		h.send(reset) // The device has sent the reply, but it is not read yet.
		if got := h.receive(reply); got != reply {
			t.Fatalf("superseded reply changed: %s", got)
		}
		if got := h.send(harnessRequest); got != harnessRequest+"\r\n" {
			t.Fatalf("after %s, a late reply's keys were used: %q", reset, got)
		}
	}
}

// A reply nothing is waiting for, a repeat of the last one included, must
// not start a session again at sequence 1 under the same keys.
func TestRPC1RepeatedVerifyReplyCannotReuseNonce(t *testing.T) {
	h := newGateHarness(t)
	secret := harnessSecret(0)
	reply := h.verified(secret)
	first := h.send(harnessRequest)
	if got := h.receive(reply); got != reply {
		t.Fatalf("repeated reply changed: %s", got)
	}
	second := h.send(harnessRequest)
	if a, b := opened(t, secret, first), opened(t, secret, second); a.Seq != 1 || b.Seq != 2 || a.Nonce == b.Nonce {
		t.Fatalf("sequences %d then %d", a.Seq, b.Seq)
	}
}

func TestRPC1UnsolicitedVerifyReply(t *testing.T) {
	h := newGateHarness(t)
	h.challenge(1)
	reply := h.verifyReply(2, harnessSecret(0))
	if got := h.receive(reply); got != reply {
		t.Fatalf("unsolicited reply changed: %s", got)
	}
	if got := h.send(harnessRequest); got != harnessRequest+"\r\n" {
		t.Fatalf("unsolicited reply installed keys: %q", got)
	}
}

// The same secret in a later envelope, even for a pending request, would
// restart its counters; the connection stays ungated instead.
func TestRPC1RepeatedEnvelope(t *testing.T) {
	var logs testlog.Buffer
	h := newGateHarness(t)
	h.g.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	secret := harnessSecret(0)
	h.verified(secret)
	if got := opened(t, secret, h.send(harnessRequest)); got.Seq != 1 {
		t.Fatalf("first sequence %d", got.Seq)
	}
	h.send(verifyRequest(3))
	again := h.verifyReply(3, secret) // wrapped afresh: other bytes, same secret
	if got := h.receive(again); got != again {
		t.Fatalf("repeated envelope reply changed: %s", got)
	}
	if got := h.send(harnessRequest); got != harnessRequest+"\r\n" {
		t.Fatalf("repeated envelope installed: %q", got)
	}
	if !logged(logs.String(), `"msg":"rpc1_unavailable"`, `"reason":"repeated_envelope"`) {
		t.Fatalf("logs: %s", logs.String())
	}
}

// R10: the device answers a mistyped verify_client 105 before it resets
// anything, so both directions keep their session and counters.
func TestRPC1TypeRejectedVerifyKeepsKeys(t *testing.T) {
	for _, params := range []string{`{"sign":false,"data":1}`, `{"sign":"s","data":null}`, `[7,"d"]`, `["s",{}]`} {
		h := newGateHarness(t)
		secret := harnessSecret(0)
		h.verified(secret)
		device := rpc1device.Derive(secret)
		if got := opened(t, secret, h.send(harnessRequest)); got.Seq != 1 {
			t.Fatalf("first sequence %d", got.Seq)
		}
		rejected := `{"id":3,"method":"verify_client","params":` + params + `}`
		if got := h.send(rejected); got != rejected+"\r\n" {
			t.Fatalf("verify_client sent as %q", got)
		}
		reply := `{"jsonrpc":"2.0","method":"verify_client","error":"expected string param","code":105,"id":3}`
		if got := h.receive(reply); got != reply {
			t.Fatal(got)
		}
		if got := h.receive(device.ToClient(1, `{"Event":"PiStatus"}`)); got != `{"Event":"PiStatus"}` {
			t.Fatalf("%s: event %q", params, got)
		}
		if got := opened(t, secret, h.send(harnessRequest)); got.Seq != 2 {
			t.Fatalf("%s: next sequence %d", params, got.Seq)
		}
	}
}

func TestRPC1ResettingRequests(t *testing.T) {
	for request, want := range map[string]bool{
		`{"id":1,"method":"get_verify_str"}`:                                   true,
		`{"id":1,"method":"get_verify_str","params":7}`:                        true,
		`{"method":"get_verify_str"}`:                                          false, // 200
		`{"id":1,"method":"verify_client","params":{"sign":"s","data":"d"}}`:   true,
		`{"id":1,"method":"verify_client","params":{"sign":"s"}}`:              true,
		`{"id":1,"method":"verify_client","params":{"data":"d","other":1}}`:    true,
		`{"id":1,"method":"verify_client","params":["s","d",3]}`:               true,
		`{"id":1,"method":"verify_client","params":[]}`:                        true,
		`{"id":1,"method":"verify_client"}`:                                    true, // unresolved shapes reset
		`{"id":1,"method":"verify_client","params":"s"}`:                       true,
		`{"id":1,"method":"verify_client","params":{"sign":1,"data":"d"}}`:     false, // 105
		`{"id":1,"method":"verify_client","params":{"sign":"s","data":false}}`: false,
		`{"id":1,"method":"verify_client","params":["s",null]}`:                false,
		`{"id":1,"method":"test_connection"}`:                                  false,
	} {
		var r controlRequest
		if err := json.Unmarshal([]byte(request), &r); err != nil {
			t.Fatal(err)
		}
		if got := r.resets(); got != want {
			t.Errorf("%s: resets %v", request, got)
		}
	}
	if canonicalID(jsontext.Value(" 2.0")) != canonicalID(jsontext.Value("2")) {
		t.Error("ids that are the same number differ")
	}
}

// A reply matches its request by method and id, whatever the spelling.
func TestRPC1ReplyMatchesRequestID(t *testing.T) {
	h := newGateHarness(t)
	h.challenge(1)
	h.send(`{"id":2.0,"method":"verify_client","params":{"sign":"s","data":"d"}}`)
	if got := h.receive(strings.Replace(h.verifyReply(2, harnessSecret(0)), `"id":2`, `"id":3`, 1)); !strings.Contains(got, "msg_fmt") {
		t.Fatal("a reply to another id installed keys")
	}
	if got := h.receive(h.verifyReply(2, harnessSecret(1))); strings.Contains(got, "msg_fmt") {
		t.Fatalf("the matching reply did not: %s", got)
	}
}

func TestRPC1HandshakeQueueBounded(t *testing.T) {
	g := newControlGate(nil)
	var out bytes.Buffer
	for id := range maxPendingHandshakes + 1 {
		_, err := (controlRequestWriter{g, &out}).Write(fmt.Appendf(nil, `{"id":%d,"method":"get_verify_str"}`+"\r\n", id))
		if want := id == maxPendingHandshakes; errors.Is(err, errHandshakeOverflow) != want {
			t.Fatalf("request %d: %v", id, err)
		}
	}
}

// The device's 105 to a mistyped verify_client leaves the session armed: an
// encrypted request and encrypted events follow with counters continuing.
func TestRPC1TypeRejectedVerifyKeepsSession(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	client := startControlProxy(t, d, 4700, nil)()
	client.handshake()
	expectEcho(t, client.call("get_device_state"), "get_device_state")
	client.n++
	client.write(fmt.Sprintf(`{"id":%d,"method":"verify_client","params":{"sign":1,"data":"synthetic"}}`, client.n))
	if reply := client.read(); !strings.Contains(reply, `"code":105`) {
		t.Fatalf("verify_client reply %s", reply)
	}
	client.send("emit_events")
	if got := client.read(); got != `{"Event":"PiStatus","Timestamp":"2.000000001","temp":20.5}` {
		t.Fatalf("event %s", got)
	}
	client.read()
	client.read()
	expectEcho(t, client.call("iscope_get_app_state"), "iscope_get_app_state")
	received, _, closes := d.snapshot()
	if len(closes) != 0 {
		t.Fatalf("device closed: %v", closes)
	}
	var sequences []uint64
	for _, r := range received {
		if r.encrypted {
			sequences = append(sequences, r.seq)
		}
	}
	if fmt.Sprint(sequences) != "[1 2 3]" || len(d.sessions) != 1 {
		t.Fatalf("device received %+v", received)
	}
	var sent []string
	d.note(func() { sent = slices.Clone(d.sent) })
	// The rejected reply was plaintext; the event and the replies after it
	// are records 2, 3 and 4 of the one session (1 was get_device_state's).
	if records := slices.DeleteFunc(sent[2:], func(line string) bool { return !strings.HasPrefix(line, "rpc1:") }); len(records) != 4 {
		t.Fatalf("device sent %q", sent)
	}
}

// Once armed, the device answers the spec's six exceptions in plaintext
// between its records; the client sees every line in order.
func TestRPC1PlaintextRepliesInterleave(t *testing.T) {
	d := newFakeDevice(t, "rpc1")
	client := startControlProxy(t, d, 4700, nil)()
	client.handshake()
	for _, method := range []string{"get_device_state", "test_connection", "iscope_get_app_state", "pi_get_ap", "get_device_state"} {
		expectEcho(t, client.call(method), method)
	}
	var sent []string
	d.note(func() { sent = slices.Clone(d.sent) })
	var kinds []bool
	for _, line := range sent[2:] {
		kinds = append(kinds, strings.HasPrefix(line, "rpc1:"))
	}
	if fmt.Sprint(kinds) != "[true false true false true]" {
		t.Fatalf("device sent %q", sent)
	}
}

// A record's plaintext may be a batch; it reaches the client unchanged.
func TestRPC1DecryptedBatchUnchanged(t *testing.T) {
	h := newGateHarness(t)
	secret := harnessSecret(0)
	h.verified(secret)
	device := rpc1device.Derive(secret)
	for i, batch := range []string{
		`[{"jsonrpc":"2.0","method":"get_device_state","result":{},"code":0,"id":9},{"Event":"PiStatus"}]`,
		`[{"jsonrpc":"2.0","method":"verify_client","result":{"key_envelope":{"msg_fmt":"rpc1"}},"code":0,"id":2}]`,
		`[]`,
	} {
		if got := h.receive(device.ToClient(uint64(i+1), batch)); got != batch {
			t.Fatalf("batch became %s", got)
		}
	}
}

// Only the newest pending get_verify_str's reply supplies the challenge.
func TestRPC1ChallengeFromLatestRequest(t *testing.T) {
	h := newGateHarness(t)
	h.send(`{"id":1,"method":"get_verify_str"}`)
	h.send(`{"id":2,"method":"get_verify_str"}`)
	h.send(verifyRequest(3))
	h.receive(fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":1}`, harnessChallenge))
	// A device that skipped id 2's reply: the older challenge must not serve.
	if got := h.receive(h.verifyReply(3, harnessSecret(0))); !strings.Contains(got, "msg_fmt") {
		t.Fatalf("an older challenge opened a session: %s", got)
	}
}

// pipeBridge runs bridgeControl between two pipes and returns the client's
// and the device's ends.
func pipeBridge(t *testing.T, g *controlGate) (app, device net.Conn) {
	t.Helper()
	app, local := net.Pipe()
	remote, device := net.Pipe()
	done := make(chan bridgeResult, 1)
	go func() { done <- bridgeControl(local, remote, local, true, g, nil) }()
	t.Cleanup(func() {
		app.Close()
		device.Close()
		<-done
	})
	return app, device
}

// The device may send A's verify reply and a record under A before it reads
// B, already forwarded. A is superseded, so its records are dropped until B's
// reply; the client never sees one, and the connection stays open.
func TestRPC1SupersededSessionRecordsDropped(t *testing.T) {
	var logs testlog.Buffer
	h := newGateHarness(t)
	h.g.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	h.verified(harnessSecret(9))
	h.send(`{"id":3,"method":"get_verify_str"}`)
	h.receive(fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":3}`, harnessChallenge))
	h.send(verifyRequest(4))
	h.send(`{"id":5,"method":"get_verify_str"}`)
	secret := harnessSecret(0)
	h.receive(h.verifyReply(4, secret))
	device := rpc1device.Derive(secret)
	for seq := range uint64(2) {
		if got := h.receive(device.ToClient(seq+1, `{"Event":"PiStatus"}`)); got != "" {
			t.Fatalf("superseded record forwarded as %q", got)
		}
	}
	h.receive(fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":5}`, harnessChallenge))
	if !logged(logs.String(), `"level":"WARN","msg":"rpc1_record_dropped"`, `"reason":"superseded_session"`, `"records":2`) {
		t.Fatalf("logs: %s", logs.String())
	}
	next := harnessSecret(1)
	h.send(verifyRequest(6))
	if got := h.receive(h.verifyReply(6, next)); strings.Contains(got, "msg_fmt") {
		t.Fatalf("no session after the drop window: %s", got)
	}
	if got := h.receive(rpc1device.Derive(next).ToClient(1, `{"Event":"PiStatus"}`)); got != `{"Event":"PiStatus"}` {
		t.Fatalf("event %q", got)
	}
}

// The same order through the bridge, with a superseded record longer than a
// site line: the client's next line is B's reply.
func TestRPC1SupersededRecordBridgeSendsJSON(t *testing.T) {
	g := newControlGate(nil)
	h := &gateHarness{t: t, g: g}
	h.verified(harnessSecret(9))
	app, device := pipeBridge(t, g)
	secret := harnessSecret(0)
	reply := h.verifyReply(4, secret)
	challenge := fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":5}`, harnessChallenge)
	go func() {
		r := bufio.NewReader(device)
		for range 2 {
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
		}
		event := fmt.Sprintf(`{"Event":"PiStatus","pad":%q}`, strings.Repeat("p", 4*MaxSiteLine))
		_, _ = io.WriteString(device, reply+"\r\n"+rpc1device.Derive(secret).ToClient(1, event)+challenge+"\r\n")
		_, _ = io.Copy(io.Discard, r)
	}()
	if _, err := io.WriteString(app, verifyRequest(4)+"\r\n"+`{"id":5,"method":"get_verify_str"}`+"\r\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(app)
	for _, want := range []string{reply, challenge} {
		line, err := r.ReadString('\n')
		if err != nil || line != want+"\r\n" {
			t.Fatalf("client read %.200q, %v; want %.200q", line, err, want)
		}
	}
}

// The first handshake on a connection, superseded the same way: the device
// answers A with rpc1 and sends a record under A after the proxy forwarded B.
// No session was ever installed, yet A's record must not reach the client.
func TestRPC1FirstSupersededSessionNeverLeaksCiphertext(t *testing.T) {
	h := newGateHarness(t)
	h.challenge(1)
	h.send(verifyRequest(2))
	h.send(`{"id":3,"method":"get_verify_str"}`)
	secret := harnessSecret(0)
	h.receive(h.verifyReply(2, secret))
	line := rpc1device.Derive(secret).ToClient(1, `{"Event":"PiStatus"}`)
	got, err := h.g.deviceLine([]byte(line))
	if err == nil && bytes.HasPrefix(got, []byte("rpc1:")) {
		t.Fatalf("superseded session forwarded to plaintext client as raw ciphertext: %s", got)
	}
}

// The same first-handshake order through the bridge, with A's record longer
// than a site line and written in fragments: the client reads A's reply, then
// exactly B's get_verify_str reply and the device's next plaintext event. A
// read that stalls, or that returns any bytes together with an error, fails.
func TestRPC1FirstSupersededRecordBridgeEnsuresJSON(t *testing.T) {
	g := newControlGate(nil)
	g.challenge = harnessChallenge
	h := &gateHarness{t: t, g: g}
	secret := harnessSecret(0)
	reply := h.verifyReply(2, secret)
	record := rpc1device.Derive(secret).ToClient(1, fmt.Sprintf(`{"Event":"PiStatus","pad":%q}`, strings.Repeat("p", 4*MaxSiteLine)))
	reset := fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":3}`, harnessChallenge)
	event := `{"Event":"PiStatus","value":"rpc1:still a string"}`
	app, device := pipeBridge(t, g)
	go func() {
		r := bufio.NewReader(device)
		for range 2 {
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
		}
		for _, part := range []string{reply + "\r\n", record[:1], record[1:4], record[4:], reset + "\r\n", event[:7], event[7:] + "\r\n"} {
			if _, err := io.WriteString(device, part); err != nil {
				return
			}
		}
		_, _ = io.Copy(io.Discard, r)
	}()
	if _, err := io.WriteString(app, verifyRequest(2)+"\r\n"+`{"id":3,"method":"get_verify_str"}`+"\r\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(app)
	for _, want := range []string{reply, reset, event} {
		_ = app.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("client read %.200q, %v; want %.200q", line, err, want)
		}
		if line != want+"\r\n" {
			t.Fatalf("client read %.200q; want %.200q", line, want)
		}
	}
}

// Once the proxy has held a session, a record with none and no reset
// awaiting its reply closes the connection instead of reaching the client.
func TestRPC1RecordWithoutSessionCloses(t *testing.T) {
	var logs testlog.Buffer
	g := newControlGate(slog.New(slog.NewJSONHandler(&logs, nil)))
	h := &gateHarness{t: t, g: g}
	secret := harnessSecret(0)
	h.verified(secret)
	h.send(`{"id":3,"method":"get_verify_str"}`)
	app, device := pipeBridge(t, g)
	go func() {
		_, _ = io.WriteString(device, fmt.Sprintf(`{"jsonrpc":"2.0","method":"get_verify_str","result":{"str":%q},"code":0,"id":3}`+"\r\n", harnessChallenge))
		_, _ = io.WriteString(device, rpc1device.Derive(secret).ToClient(1, `{"Event":"PiStatus"}`))
	}()
	go func() { _, _ = io.Copy(io.Discard, device) }()
	_ = app.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(app)
	if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, `"get_verify_str"`) {
		t.Fatalf("reset reply %q, %v", line, err)
	}
	if line, err := r.ReadString('\n'); !errors.Is(err, io.EOF) {
		t.Fatalf("read %q, %v; want the connection closed", line, err)
	}
	if !logged(logs.String(), `"level":"WARN","msg":"rpc1_record_rejected"`, `"reason":"rpc1: no session"`) {
		t.Fatalf("logs: %s", logs.String())
	}
}

// When unwrapping fails the client holds the envelope, so the device's
// records reach it unchanged, whether or not the proxy held a session before.
func TestRPC1UnwrapFailureForwardsRecords(t *testing.T) {
	stranger, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, before := range []bool{false, true} {
		h := newGateHarness(t)
		if before {
			h.verified(harnessSecret(9))
		}
		h.challenge(3)
		h.send(verifyRequest(4))
		secret := harnessSecret(0)
		data, err := rpc1device.Wrap(&stranger.PublicKey, secret, harnessChallenge)
		if err != nil {
			t.Fatal(err)
		}
		reply := fmt.Sprintf(`{"jsonrpc":"2.0","method":"verify_client","result":{"key_envelope":{"version":1,"wrap":"RSA-OAEP-SHA256","kdf":"HKDF-SHA256","cipher":"AES-128-GCM","data":%q,"msg_fmt":"rpc1"}},"code":0,"id":4}`, data)
		if got := h.receive(reply); got != reply {
			t.Fatalf("reply changed: %s", got)
		}
		record := strings.TrimSuffix(rpc1device.Derive(secret).ToClient(1, `{"Event":"PiStatus"}`), "\r\n")
		if got := h.receive(record); got != record {
			t.Fatalf("held a session before %v: record became %q", before, got)
		}
	}
}

// A connection sets up at most maxSessionsPerConnection sessions; the next
// successful verify_client reply closes it. A repeated secret is still
// refused within the budget, without using any of it.
func TestRPC1SessionBudget(t *testing.T) {
	defer func(n int) { maxSessionsPerConnection = n }(maxSessionsPerConnection)
	maxSessionsPerConnection = 3
	var logs testlog.Buffer
	h := newGateHarness(t)
	h.g.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	h.challenge(1)
	id := 2
	verify := func(seed byte) (string, error) {
		h.send(verifyRequest(id))
		reply := h.verifyReply(id, harnessSecret(seed))
		id++
		got, err := h.g.deviceLine([]byte(reply + "\r\n"))
		return string(got), err
	}
	for _, seed := range []byte{0, 1, 0, 2} {
		if got, err := verify(seed); err != nil || strings.Contains(got, "msg_fmt") != (id == 5) {
			t.Fatalf("secret %d: %.80q, %v", seed, got, err)
		}
	}
	if got, err := verify(3); !errors.Is(err, errTooManySessions) || got != "" {
		t.Fatalf("fourth session: %.80q, %v", got, err)
	}
	if !logged(logs.String(), `"level":"WARN","msg":"rpc1_handshake_rejected"`, `"reason":"too_many_sessions"`, `"sessions":3`) {
		t.Fatalf("logs: %s", logs.String())
	}
}
