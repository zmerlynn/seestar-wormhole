package proxy

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"

	"github.com/zmerlynn/seestar-wormhole/internal/proxy/rpc1"
)

// controlGate terminates firmware 10.03's rpc1 records on one port 4700
// connection, so local clients speak plaintext JSON as with 9.75 and site
// inspection keeps reading every request. The connection is gated from a
// successful verify_client reply whose key_envelope.msg_fmt is "rpc1" and the
// app key unwraps; a request that resets the device's session (R10) ends it.
// Without msg_fmt "rpc1" no byte changes.
//
// The local-to-device worker records each resetting request in pending and
// clears the encoder before it forwards the request. The device-to-local
// worker acts only on a reply to a pending request, and publishes the
// encoder, before it forwards the verify_client reply, only when that reply
// answers the newest reset; mu makes the two exclusive. A request the client
// writes after reading that reply is therefore always encrypted, and a late,
// repeated or unsolicited reply cannot install keys.
//
// Once the proxy holds a session, no device record reaches the client raw:
// one without a session is dropped while a reset awaits its reply (it was
// sealed under a session the client abandoned) and closes the connection
// otherwise.
type controlGate struct {
	logger *slog.Logger

	mu         sync.Mutex
	encoder    *rpc1.Session      // under mu
	pending    []pendingHandshake // under mu; oldest first
	generation uint64             // under mu; resetting requests forwarded

	// The device-to-local worker alone uses these.
	decoder   *rpc1.Session
	challenge string
	opened    map[[32]byte]bool // every session's fingerprint, so none is opened twice
	armed     bool              // the proxy terminates records; an unwrap failure leaves them to the client
	dropped   int               // records dropped since the last newest reply
}

// pendingHandshake is a forwarded request that resets the device's session.
type pendingHandshake struct {
	method     string
	id         string // canonical JSON
	generation uint64
}

// maxPendingHandshakes bounds the resetting requests awaiting replies; the
// app has at most one outstanding.
const maxPendingHandshakes = 16

// maxSessionsPerConnection bounds the sessions one connection sets up, and
// so its fingerprints, which are never evicted: an evicted secret could start
// again at sequence 1. A variable so tests can lower it.
var maxSessionsPerConnection = 256

var (
	errHandshakeOverflow = errors.New("rpc1: too many handshake requests awaiting replies")
	errTooManySessions   = errors.New("rpc1: too many sessions on one connection")
	errNoSession         = errors.New("rpc1: no session")
)

func newControlGate(logger *slog.Logger) *controlGate {
	return &controlGate{logger: logger, opened: map[[32]byte]bool{}}
}

// The device accepts these unprotected on a gated connection (R34); the app
// sends only the first three unprotected (R32), and so does the proxy.
func sentUnprotected(method string) bool {
	switch method {
	case "get_verify_str", "verify_client", "test_connection":
		return true
	}
	return false
}

func handshakeMethod(method string) bool {
	return method == "get_verify_str" || method == "verify_client"
}

type controlRequest struct {
	ID     jsontext.Value `json:"id"`
	Method string         `json:"method"`
	Params jsontext.Value `json:"params"`
}

// resets reports whether the device resets the connection's session on this
// request (R10): every get_verify_str and every well-typed verify_client. A
// missing id (200) and a mistyped sign or data (105) are refused first.
func (r *controlRequest) resets() bool {
	if len(r.ID) == 0 {
		return false
	}
	switch r.Method {
	case "get_verify_str":
		return true
	case "verify_client":
		return verifyParamsTyped(r.Params)
	}
	return false
}

// verifyParamsTyped is false when sign or data, in the object or the
// positional form, is present but not a string. Other params shapes are
// unresolved in the spec and count as well typed.
func verifyParamsTyped(params jsontext.Value) bool {
	var fields []jsontext.Value
	switch params.Kind() {
	case '{':
		var object struct {
			Sign jsontext.Value `json:"sign"`
			Data jsontext.Value `json:"data"`
		}
		if json.Unmarshal(params, &object) != nil {
			return true
		}
		fields = []jsontext.Value{object.Sign, object.Data}
	case '[':
		if json.Unmarshal(params, &fields) != nil {
			return true
		}
	}
	for _, field := range fields[:min(2, len(fields))] {
		if len(field) > 0 && field.Kind() != '"' {
			return false
		}
	}
	return true
}

// canonicalID compares ids as the device echoes them: same value, any spelling.
func canonicalID(id jsontext.Value) string {
	id = bytes.Clone(id)
	_ = id.Canonicalize()
	return string(id)
}

// request records a resetting request and returns the encoder for the rest.
func (g *controlGate) request(r *controlRequest) (*rpc1.Session, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !r.resets() {
		return g.encoder, nil
	}
	if len(g.pending) == maxPendingHandshakes {
		if g.logger != nil {
			g.logger.Warn("rpc1_handshake_rejected", "reason", "too_many_pending", "pending", len(g.pending))
		}
		return nil, errHandshakeOverflow
	}
	g.generation++
	g.encoder = nil
	g.pending = append(g.pending, pendingHandshake{method: r.Method, id: canonicalID(r.ID), generation: g.generation})
	return nil, nil
}

// answer removes the pending request a reply answers, with any older one,
// since the device answers in order. It reports whether there was one,
// whether no get_verify_str is pending after it, and whether it is the
// newest reset. The caller holds mu.
func (g *controlGate) answer(method string, id jsontext.Value) (found, lastChallenge, newest bool) {
	key := canonicalID(id)
	for i, p := range g.pending {
		if p.method != method || p.id != key {
			continue
		}
		g.pending = append(g.pending[:0], g.pending[i+1:]...)
		lastChallenge = !slices.ContainsFunc(g.pending, func(p pendingHandshake) bool { return p.method == "get_verify_str" })
		return true, lastChallenge, p.generation == g.generation
	}
	return false, false, false
}

// controlRequestWriter receives one inspected CRLF frame per Write from copySite.
type controlRequestWriter struct {
	gate *controlGate
	dst  io.Writer
}

func (w controlRequestWriter) Write(frame []byte) (int, error) {
	message := bytes.TrimSpace(frame)
	var request controlRequest
	_ = json.Unmarshal(message, &request) // site inspection let only objects with a string method through
	session, err := w.gate.request(&request)
	if err != nil {
		return 0, err
	}
	if session == nil || sentUnprotected(request.Method) {
		return w.dst.Write(frame)
	}
	if len(message) == 0 {
		return len(frame), nil // A blank separator is not a message.
	}
	// Valid JSON holds CR and LF only as whitespace between tokens.
	message = bytes.ReplaceAll(bytes.ReplaceAll(message, []byte("\r"), nil), []byte("\n"), nil)
	line, err := session.Encode(message)
	if err != nil {
		return 0, err
	}
	if err := writeSite(w.dst, line); err != nil {
		return 0, err
	}
	return len(frame), nil
}

// lineMode reports whether device lines must be read whole: to decode
// records, to read a handshake reply, or, once armed, to drop or reject a
// record with no session instead of streaming it raw.
func (g *controlGate) lineMode() bool {
	return g.decoder != nil || g.armed || g.resetting()
}

// resetting reports whether a resetting request awaits its reply.
func (g *controlGate) resetting() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending) > 0
}

// readLine reads one device line. A record line may reach rpc1.MaxLine; any
// other line is returned unfinished after MaxSiteLine bytes, since no
// handshake reply is that long, and the caller streams the rest.
func (g *controlGate) readLine(r *bufio.Reader) (line []byte, whole bool, err error) {
	for {
		part, readErr := r.ReadSlice('\n')
		line = append(line, part...)
		if readErr == nil || !errors.Is(readErr, bufio.ErrBufferFull) {
			return line, true, readErr
		}
		record := (g.decoder != nil || g.armed) && bytes.HasPrefix(line, []byte(rpc1.Prefix))
		if !record && len(line) >= MaxSiteLine {
			return line, false, nil
		}
		if record && len(line) > rpc1.MaxLine {
			return nil, false, g.rejectRecord(rpc1.ErrRecord)
		}
	}
}

func (g *controlGate) rejectRecord(err error) error {
	if g.logger != nil {
		g.logger.Warn("rpc1_record_rejected", "reason", err.Error())
	}
	return err
}

// endDropWindow logs the records dropped since the last newest reply.
func (g *controlGate) endDropWindow() {
	if g.dropped > 0 && g.logger != nil {
		g.logger.Warn("rpc1_record_dropped", "reason", "superseded_session", "records", g.dropped)
	}
	g.dropped = 0
}

// deviceLine returns what to forward for one whole device line; nothing for
// a dropped record.
func (g *controlGate) deviceLine(line []byte) ([]byte, error) {
	if bytes.HasPrefix(line, []byte(rpc1.Prefix)) {
		switch {
		case g.decoder != nil:
			message, err := g.decoder.Decode(line)
			if err != nil {
				return nil, g.rejectRecord(err)
			}
			message, err = g.observe(message)
			if err != nil {
				return nil, err
			}
			return append(message, '\r', '\n'), nil
		case g.armed && g.resetting():
			g.dropped++
			return nil, nil
		case g.armed:
			return nil, g.rejectRecord(errNoSession)
		}
	}
	body := bytes.TrimRight(line, "\r\n")
	observed, err := g.observe(body)
	if err != nil {
		return nil, err
	}
	if len(observed) == len(body) {
		return line, nil // observe only ever removes a member
	}
	return append(observed, line[len(body):]...), nil
}

type verifyReply struct {
	ID     jsontext.Value `json:"id"`
	Method string         `json:"method"`
	Code   jsontext.Value `json:"code"`
	Result jsontext.Value `json:"result"`
}

type keyEnvelope struct {
	Version jsontext.Value `json:"version"`
	Wrap    string         `json:"wrap"`
	KDF     string         `json:"kdf"`
	Cipher  string         `json:"cipher"`
	Data    string         `json:"data"`
	MsgFmt  *string        `json:"msg_fmt"`
}

// observe follows the handshake replies and returns the message to forward:
// unchanged, except a verify_client reply that set up a session loses its
// msg_fmt member. Only a reply to a pending request counts; a late,
// repeated or unsolicited one changes nothing. A session past
// maxSessionsPerConnection is an error.
func (g *controlGate) observe(message []byte) ([]byte, error) {
	if !bytes.Contains(message, []byte("verify_")) {
		return message, nil
	}
	var reply verifyReply
	if json.Unmarshal(message, &reply) != nil || !handshakeMethod(reply.Method) {
		return message, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	found, lastChallenge, newest := g.answer(reply.Method, reply.ID)
	if !found {
		return message, nil
	}
	if newest {
		g.endDropWindow()
	}
	// The device reset when it read the request; records before this reply
	// were the old session's.
	g.decoder = nil
	if reply.Method == "get_verify_str" {
		var result struct {
			Str string `json:"str"`
		}
		g.challenge = ""
		if lastChallenge && json.Unmarshal(reply.Result, &result) == nil {
			g.challenge = result.Str
		}
		return message, nil
	}
	var result struct {
		KeyEnvelope *keyEnvelope `json:"key_envelope"`
	}
	if string(reply.Code) != "0" || reply.Result.Kind() != '{' || json.Unmarshal(reply.Result, &result) != nil || result.KeyEnvelope == nil || result.KeyEnvelope.MsgFmt == nil || *result.KeyEnvelope.MsgFmt != "rpc1" {
		return message, nil
	}
	// The device now sends records, even under a session never unwrapped.
	g.armed = true
	if !newest {
		return message, nil // A newer reset is already on its way; its window drops these records.
	}
	envelope := result.KeyEnvelope
	reason := ""
	switch {
	case string(envelope.Version) != "1" || envelope.Wrap != "RSA-OAEP-SHA256" || envelope.KDF != "HKDF-SHA256" || envelope.Cipher != "AES-128-GCM":
		reason = "unexpected_envelope"
	case g.challenge == "":
		reason = "no_challenge"
	}
	var session *rpc1.Session
	if reason == "" {
		var err error
		if session, err = rpc1.Open(envelope.Data, g.challenge); err != nil {
			reason = "unwrap_failed"
		} else if g.opened[session.Fingerprint()] {
			// Its counters would start again at 1 under the same keys.
			reason = "repeated_envelope"
		} else if len(g.opened) >= maxSessionsPerConnection {
			if g.logger != nil {
				g.logger.Warn("rpc1_handshake_rejected", "reason", "too_many_sessions", "sessions", len(g.opened))
			}
			return nil, errTooManySessions
		} else {
			g.opened[session.Fingerprint()] = true
		}
	}
	var rewritten []byte
	if reason == "" {
		if rewritten = withoutMsgFmt(message); rewritten == nil {
			reason = "unexpected_reply"
		}
	}
	if reason != "" {
		if g.logger != nil {
			g.logger.Error("rpc1_unavailable", "reason", reason, "effect", "requests requiring rpc1 will be refused")
		}
		g.armed = false // The client holds the envelope and reads the records.
		return message, nil
	}
	g.decoder = session
	g.encoder = session
	if g.logger != nil {
		g.logger.Info("rpc1_ready")
	}
	return rewritten, nil
}

// withoutMsgFmt removes result.key_envelope.msg_fmt and keeps every other
// byte of the reply; nil if the member is not found exactly once.
func withoutMsgFmt(message []byte) []byte {
	dec := jsontext.NewDecoder(bytes.NewReader(message))
	start, end := -1, -1
	var walk func(depth int) error
	walk = func(depth int) error {
		if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '{' {
			return errors.New("not an object")
		}
		first := true
		for dec.PeekKind() != '}' {
			before := int(dec.InputOffset())
			name, err := dec.ReadToken()
			if err != nil {
				return err
			}
			switch {
			case depth == 0 && name.String() == "result" || depth == 1 && name.String() == "key_envelope":
				if dec.PeekKind() != '{' {
					return errors.New("not an object")
				}
				if err := walk(depth + 1); err != nil {
					return err
				}
			case depth == 2 && name.String() == "msg_fmt":
				if err := dec.SkipValue(); err != nil {
					return err
				}
				if start >= 0 {
					return errors.New("repeated")
				}
				start, end = before, int(dec.InputOffset())
				if first {
					// Take the comma after the member instead of the one before.
					start = before + bytes.IndexByte(message[before:], '"')
					if dec.PeekKind() != '}' {
						end += bytes.IndexByte(message[end:], ',') + 1
					}
				}
			default:
				if err := dec.SkipValue(); err != nil {
					return err
				}
			}
			first = false
		}
		_, err := dec.ReadToken()
		return err
	}
	if walk(0) != nil || start < 0 {
		return nil
	}
	return append(bytes.Clone(message[:start]), message[end:]...)
}

// copyControl is copyDevice for port 4700. It streams like copyDevice and
// reads whole lines only while lineMode holds.
func (w *siteClientWriter) copyControl(src io.Reader, g *controlGate) error {
	r := bufio.NewReaderSize(src, MaxSiteLine)
	locked := false
	defer g.endDropWindow()
	defer func() {
		if locked {
			w.mu.Unlock()
		}
	}()
	lock := func() {
		if !locked {
			w.mu.Lock()
			locked = true
		}
	}
	atStart := true
	for {
		var part []byte
		var err error
		ended := false
		// Wait for the line's first byte before choosing: the request that
		// makes a reply need line mode may still be on its way out.
		_, err = r.Peek(1)
		switch {
		case err != nil:
		case atStart && g.lineMode():
			var line []byte
			var whole bool
			line, whole, err = g.readLine(r)
			if whole && len(line) > 0 {
				if line, err = g.deviceLine(line); err != nil {
					return err
				}
			}
			part, ended = line, whole && bytes.HasSuffix(line, []byte("\n"))
		default:
			part, _ = r.Peek(r.Buffered())
			if end := bytes.IndexByte(part, '\n'); end >= 0 {
				part, ended = part[:end+1], true
			}
			_, _ = r.Discard(len(part)) // part stays valid until the next read
		}
		if len(part) > 0 {
			lock()
			if writeErr := writeSite(w.writer, part); writeErr != nil {
				return writeErr
			}
			if ended {
				w.mu.Unlock()
				locked = false
			}
			atStart = ended
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				// As copyDevice: retire local replies before releasing the
				// final frame lock or sending FIN.
				lock()
				w.closed = true
				return nil
			}
			return err
		}
	}
}
