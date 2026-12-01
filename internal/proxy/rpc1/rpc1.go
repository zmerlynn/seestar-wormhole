// Package rpc1 encodes and decodes firmware 10.03's whole-message records on
// the control port: a JSON message sealed with AES-128-GCM under keys derived
// from the verify_client key envelope, sent as "rpc1:" and base64.
//
// The wire rules are R9-R21 and R29-R37 of the spec's secure-communication
// chapter, from static analysis; no 10.03 device has been observed.
package rpc1

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"math"
	"sync"
)

// appKeyPEM is the Seestar iOS app's bundle resource my_private.pem (app
// 3.4.1 and 3.5.0), the same key in every install. The device wraps each
// session secret to its public half.
//
//go:embed app_key.pem
var appKeyPEM []byte

const (
	// Prefix starts every record line.
	Prefix = "rpc1:"
	// MaxPlaintext bounds one message, without its line break (R31).
	MaxPlaintext = 2 << 20
	// MaxLine bounds a record line: the prefix, the base64 of the largest
	// record and CRLF.
	MaxLine = len(Prefix) + (maxRecord+2)/3*4 + 2

	secretSize = 48
	headerSize = 36
	tagSize    = 16
	minRecord  = headerSize + tagSize
	maxRecord  = minRecord + MaxPlaintext
)

// Errors never carry key material, nonces or message text.
var (
	ErrEnvelope  = errors.New("rpc1: key envelope cannot be unwrapped")
	ErrRecord    = errors.New("rpc1: malformed record")
	ErrSession   = errors.New("rpc1: record is for another session")
	ErrReplay    = errors.New("rpc1: sequence did not increase")
	ErrTag       = errors.New("rpc1: authentication failed")
	ErrMessage   = errors.New("rpc1: message cannot be sent as a record")
	ErrExhausted = errors.New("rpc1: sequence exhausted")
)

var appKey = sync.OnceValues(func() (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(appKeyPEM)
	if block == nil {
		return nil, errors.New("rpc1: embedded key is not PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("rpc1: embedded key is not RSA")
	}
	return rsaKey, nil
})

type direction struct {
	aead   cipher.AEAD
	prefix [4]byte
	marker byte // the AAD direction byte: 0 to the device, 1 from it
}

// Session is one verified connection's record state. Encode (client to
// device) and Decode (device to client) keep separate counters, so one
// goroutine may encode while another decodes; neither is safe for
// concurrent calls of itself.
type Session struct {
	id          [16]byte
	fingerprint [32]byte
	c2s, s2c    direction
	sent        uint64 // last sequence encoded; Encode only
	accepted    uint64 // last sequence decoded; Decode only
}

// Open unwraps a verify_client key envelope's data with the app key and the
// challenge of the get_verify_str reply that preceded it (R13, R15).
func Open(data, challenge string) (*Session, error) {
	key, err := appKey()
	if err != nil {
		return nil, err
	}
	wrapped, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, ErrEnvelope
	}
	secret, err := rsa.DecryptOAEP(sha256.New(), nil, key, wrapped, []byte("seestar-rpc-envelope-v1:"+challenge))
	if err != nil || len(secret) != secretSize {
		return nil, ErrEnvelope
	}
	return newSession(secret)
}

// sessionID is the record's session identifier. The spec calls it the first
// 16 bytes of a buffer the session generates at creation; a client can only
// learn it from the secret, so this takes the secret's first 16 bytes.
func sessionID(secret []byte) [16]byte {
	return [16]byte(secret[:16])
}

// Fingerprint identifies the session's secret without revealing it: two
// sessions with the same fingerprint share every key and nonce prefix.
func (s *Session) Fingerprint() [32]byte { return s.fingerprint }

func newSession(secret []byte) (*Session, error) {
	s := &Session{id: sessionID(secret), fingerprint: sha256.Sum256(secret)}
	for _, d := range []struct {
		dir    *direction
		name   string
		marker byte
	}{{&s.c2s, "c2s", 0}, {&s.s2c, "s2c", 1}} {
		// R16 with the json context of R30: salt is bytes 0-15, input key
		// material bytes 16-47; 16 key bytes, then 4 nonce-prefix bytes.
		okm, err := hkdf.Key(sha256.New, secret[16:], secret[:16], "seestar-rpc-v1/json/"+d.name, 20)
		if err != nil {
			return nil, err
		}
		block, err := aes.NewCipher(okm[:16])
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		*d.dir = direction{aead: aead, prefix: [4]byte(okm[16:20]), marker: d.marker}
	}
	return s, nil
}

// aad is R18's associated data with R30's context strings: json and three
// empty strings.
func (d *direction) aad(header []byte) []byte {
	aad := make([]byte, 0, 16+1+headerSize+12)
	aad = append(aad, "seestar-field-v1"...)
	aad = append(aad, d.marker)
	aad = append(aad, header...)
	return append(aad, 0, 4, 'j', 's', 'o', 'n', 0, 0, 0, 0, 0, 0)
}

// Encode seals one JSON message, which must have no CR, LF or NUL, as a
// record line ending in CRLF. Sequences start at 1 and are never reused.
func (s *Session) Encode(message []byte) ([]byte, error) {
	if len(message) > MaxPlaintext || bytes.ContainsAny(message, "\r\n\x00") {
		return nil, ErrMessage
	}
	if s.sent == math.MaxUint64 {
		return nil, ErrExhausted
	}
	s.sent++
	record := make([]byte, headerSize, headerSize+len(message)+tagSize)
	copy(record, s.id[:])
	binary.BigEndian.PutUint64(record[16:], s.sent)
	copy(record[24:], s.c2s.prefix[:])
	binary.BigEndian.PutUint64(record[28:], s.sent)
	record = s.c2s.aead.Seal(record, record[24:36], message, s.c2s.aad(record[:headerSize]))
	line := make([]byte, 0, len(Prefix)+base64.StdEncoding.EncodedLen(len(record))+2)
	line = append(line, Prefix...)
	line = base64.StdEncoding.AppendEncode(line, record)
	return append(line, '\r', '\n'), nil
}

// Decode opens one device record line, with or without its line break, and
// returns the JSON message. Each accepted sequence must exceed the last.
func (s *Session) Decode(line []byte) ([]byte, error) {
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	text, ok := bytes.CutPrefix(line, []byte(Prefix))
	if !ok || len(text) > MaxLine {
		return nil, ErrRecord
	}
	record, err := base64.StdEncoding.Strict().AppendDecode(nil, text)
	// R31: canonical base64 only.
	if err != nil || len(record) < minRecord || len(record) > maxRecord || !bytes.Equal(base64.StdEncoding.AppendEncode(nil, record), text) {
		return nil, ErrRecord
	}
	header := record[:headerSize]
	if !bytes.Equal(header[:16], s.id[:]) {
		return nil, ErrSession
	}
	// R17: the nonce is the prefix and the header's sequence again.
	if !bytes.Equal(header[24:28], s.s2c.prefix[:]) || !bytes.Equal(header[28:36], header[16:24]) {
		return nil, ErrRecord
	}
	seq := binary.BigEndian.Uint64(header[16:24])
	if seq <= s.accepted {
		return nil, ErrReplay
	}
	message, err := s.s2c.aead.Open(nil, header[24:36], record[headerSize:], s.s2c.aad(header))
	if err != nil {
		return nil, ErrTag
	}
	if bytes.IndexByte(message, 0) >= 0 {
		return nil, ErrRecord
	}
	s.accepted = seq
	return message, nil
}
