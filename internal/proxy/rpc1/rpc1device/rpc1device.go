// Package rpc1device is the device side of rpc1 for tests, written from the
// spec text (secure-communication R13-R21, R29-R31) independently of package
// rpc1, so a misreading in one is not mirrored in the other. It is never
// linked into a command.
package rpc1device

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
)

// PublicKey returns the public half of a PKCS#8 RSA private key in PEM.
func PublicKey(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	private, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not RSA")
	}
	return &private.PublicKey, nil
}

// Wrap is R13: RSA-OAEP, SHA-256 for OAEP and MGF1, label
// "seestar-rpc-envelope-v1:" and the challenge; base64 for key_envelope.data.
func Wrap(public *rsa.PublicKey, secret []byte, challenge string) (string, error) {
	ciphertext, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, public, secret, []byte("seestar-rpc-envelope-v1:"+challenge))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// hkdf is RFC 5869 with SHA-256, written out rather than borrowed.
func hkdf(salt, ikm []byte, info string, n int) []byte {
	extract := hmac.New(sha256.New, salt)
	extract.Write(ikm)
	prk := extract.Sum(nil)
	var okm, previous []byte
	for counter := byte(1); len(okm) < n; counter++ {
		expand := hmac.New(sha256.New, prk)
		expand.Write(previous)
		expand.Write([]byte(info))
		expand.Write([]byte{counter})
		previous = expand.Sum(nil)
		okm = append(okm, previous...)
	}
	return okm[:n]
}

type keys struct {
	gcm    cipher.AEAD
	prefix []byte
}

// Keys is one session as the device holds it.
type Keys struct {
	id       []byte
	toDevice keys // c2s
	toClient keys // s2c
}

// Derive is R16 with R30's json context. The session identifier is the HKDF
// salt, the secret's first 16 bytes, as static analysis of firmware 10.03 and
// app 3.5.0 establishes.
func Derive(secret []byte) *Keys {
	derive := func(name string) keys {
		okm := hkdf(secret[0:16], secret[16:48], "seestar-rpc-v1/json/"+name, 20)
		block, err := aes.NewCipher(okm[0:16])
		if err != nil {
			panic(err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			panic(err)
		}
		return keys{gcm: gcm, prefix: okm[16:20]}
	}
	return &Keys{id: append([]byte(nil), secret[0:16]...), toDevice: derive("c2s"), toClient: derive("s2c")}
}

func be64(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

func aad(direction byte, header []byte) []byte {
	out := []byte("seestar-field-v1")
	out = append(out, direction)
	out = append(out, header...)
	for _, context := range []string{"json", "", "", ""} {
		out = append(out, byte(len(context)>>8), byte(len(context)))
		out = append(out, context...)
	}
	return out
}

func seal(k keys, id []byte, direction byte, seq uint64, message string) string {
	var header []byte
	header = append(header, id...)
	header = append(header, be64(seq)...)
	header = append(header, k.prefix...)
	header = append(header, be64(seq)...)
	sealed := k.gcm.Seal(nil, header[24:36], []byte(message), aad(direction, header))
	return "rpc1:" + base64.StdEncoding.EncodeToString(append(header, sealed...)) + "\r\n"
}

// ToClient seals a device message as a record line, CRLF included.
func (k *Keys) ToClient(seq uint64, message string) string {
	return seal(k.toClient, k.id, 1, seq, message)
}

// ToDevice seals a client message the way the app would.
func (k *Keys) ToDevice(seq uint64, message string) string {
	return seal(k.toDevice, k.id, 0, seq, message)
}

// Received is a decoded client record and its header fields.
type Received struct {
	Seq     uint64
	Nonce   string
	Message string
}

// Open checks a client record line (no line break) as the device would.
// The caller enforces the replay rule on Seq.
func (k *Keys) Open(line string) (Received, error) {
	text, ok := strings.CutPrefix(line, "rpc1:")
	if !ok {
		return Received{}, errors.New("plaintext")
	}
	record, err := base64.StdEncoding.DecodeString(text)
	if err != nil || base64.StdEncoding.EncodeToString(record) != text {
		return Received{}, errors.New("base64")
	}
	if len(record) < 52 || len(record) > 2097204 {
		return Received{}, errors.New("size")
	}
	header := record[:36]
	if string(header[0:16]) != string(k.id) {
		return Received{}, errors.New("session")
	}
	if string(header[24:28]) != string(k.toDevice.prefix) {
		return Received{}, errors.New("nonce prefix")
	}
	var seq uint64
	for _, b := range header[16:24] {
		seq = seq<<8 | uint64(b)
	}
	if string(header[28:36]) != string(header[16:24]) {
		return Received{}, errors.New("nonce sequence")
	}
	message, err := k.toDevice.gcm.Open(nil, header[24:36], record[36:], aad(0, header))
	if err != nil {
		return Received{}, errors.New("tag")
	}
	if strings.ContainsRune(string(message), 0) {
		return Received{}, errors.New("nul")
	}
	return Received{Seq: seq, Nonce: string(header[24:36]), Message: string(message)}, nil
}
