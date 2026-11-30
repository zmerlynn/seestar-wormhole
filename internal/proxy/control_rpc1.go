package proxy

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"

	"github.com/zmerlynn/seestar-wormhole/internal/proxy/rpc1"
)

// controlGate terminates firmware 10.03's rpc1 records on one port 4700
// connection, so local clients speak plaintext JSON as with 9.75 and site
// inspection keeps reading every request. The connection is gated from a
// successful verify_client reply whose key_envelope.msg_fmt is "rpc1" and the
// app key unwraps; get_verify_str and verify_client end the session (R10).
// Without msg_fmt "rpc1" no byte changes.
//
// The device-to-local worker owns decoder and challenge. It publishes the
// encoder before it forwards the verify_client reply, so a request the
// client writes after reading that reply is always encrypted. The
// local-to-device worker clears the encoder before it forwards a handshake
// request.
type controlGate struct {
	logger    *slog.Logger
	encoder   atomic.Pointer[rpc1.Session]
	handshake atomic.Int32 // handshake requests forwarded whose replies are not yet seen
	decoder   *rpc1.Session
	challenge string
}

func newControlGate(logger *slog.Logger) *controlGate { return &controlGate{logger: logger} }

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

// messageMethod reads a message's top-level method; "" when there is none.
func messageMethod(message []byte) string {
	var envelope struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(message, &envelope)
	return envelope.Method
}

// controlRequestWriter receives one inspected CRLF frame per Write from copySite.
type controlRequestWriter struct {
	gate *controlGate
	dst  io.Writer
}

func (w controlRequestWriter) Write(frame []byte) (int, error) {
	message := bytes.TrimSpace(frame)
	method := messageMethod(message)
	if handshakeMethod(method) {
		w.gate.encoder.Store(nil)
		w.gate.handshake.Add(1)
	}
	session := w.gate.encoder.Load()
	if session == nil || sentUnprotected(method) {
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
// records, or to read a handshake reply.
func (g *controlGate) lineMode() bool { return g.decoder != nil || g.handshake.Load() > 0 }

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
		record := g.decoder != nil && bytes.HasPrefix(line, []byte(rpc1.Prefix))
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

// deviceLine returns what to forward for one whole device line.
func (g *controlGate) deviceLine(line []byte) ([]byte, error) {
	if g.decoder != nil && bytes.HasPrefix(line, []byte(rpc1.Prefix)) {
		message, err := g.decoder.Decode(line)
		if err != nil {
			return nil, g.rejectRecord(err)
		}
		return append(g.observe(message), '\r', '\n'), nil
	}
	body := bytes.TrimRight(line, "\r\n")
	observed := g.observe(body)
	if len(observed) == len(body) {
		return line, nil // observe only ever removes a member
	}
	return append(observed, line[len(body):]...), nil
}

type verifyReply struct {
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
// msg_fmt member.
func (g *controlGate) observe(message []byte) []byte {
	if !bytes.Contains(message, []byte("verify_")) {
		return message
	}
	var reply verifyReply
	if json.Unmarshal(message, &reply) != nil || !handshakeMethod(reply.Method) {
		return message
	}
	// A reply the proxy forwarded no request for does not count.
	for n := g.handshake.Load(); n > 0 && !g.handshake.CompareAndSwap(n, n-1); n = g.handshake.Load() {
	}
	g.decoder = nil
	g.encoder.Store(nil)
	if reply.Method == "get_verify_str" {
		var result struct {
			Str string `json:"str"`
		}
		g.challenge = ""
		if json.Unmarshal(reply.Result, &result) == nil {
			g.challenge = result.Str
		}
		return message
	}
	var result struct {
		KeyEnvelope *keyEnvelope `json:"key_envelope"`
	}
	if string(reply.Code) != "0" || reply.Result.Kind() != '{' || json.Unmarshal(reply.Result, &result) != nil || result.KeyEnvelope == nil || result.KeyEnvelope.MsgFmt == nil || *result.KeyEnvelope.MsgFmt != "rpc1" {
		return message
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
			g.logger.Error("rpc1_unavailable", "reason", reason, "effect", "requests other than the handshake will be refused")
		}
		return message
	}
	g.decoder = session
	g.encoder.Store(session)
	if g.logger != nil {
		g.logger.Info("rpc1_ready")
	}
	return rewritten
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
