package rpc1_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zmerlynn/seestar-wormhole/internal/proxy/rpc1"
	"github.com/zmerlynn/seestar-wormhole/internal/proxy/rpc1/rpc1device"
)

const challenge = "c3ludGhldGljLWNoYWxsZW5nZS0wMDAx" // 32 characters, as R9

func fixedSecret() []byte {
	secret := make([]byte, 48)
	for i := range secret {
		secret[i] = byte(i)
	}
	return secret
}

func appPublicKey(t *testing.T) *rsa.PublicKey {
	t.Helper()
	b, err := os.ReadFile("app_key.pem")
	if err != nil {
		t.Fatal(err)
	}
	public, err := rpc1device.PublicKey(b)
	if err != nil {
		t.Fatal(err)
	}
	return public
}

// open wraps secret to the app key the way the device does and opens it.
func open(t *testing.T, secret []byte) *rpc1.Session {
	t.Helper()
	data, err := rpc1device.Wrap(appPublicKey(t), secret, challenge)
	if err != nil {
		t.Fatal(err)
	}
	s, err := rpc1.Open(data, challenge)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The known answer was computed by rpc1device, which derives keys, nonces
// and associated data from the spec text without this package, and agrees
// with a third implementation (Python's cryptography HKDF and AESGCM).
const (
	knownMessage = `{"id":3,"method":"get_device_state"}`
	knownRecord  = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAABYIarFgAAAAAAAAABz1PpLr97K1UDYJBUHi8gCsZJBJBx54rt4jQw3uVyBXXAz5JJoebRPl+yObiyjHN3VSYAdg==\r\n"
)

func TestKnownAnswer(t *testing.T) {
	if got := rpc1device.Derive(fixedSecret()).ToDevice(1, knownMessage); got != knownRecord {
		t.Fatalf("test-side encoder drifted: %q", got)
	}
	line, err := open(t, fixedSecret()).Encode([]byte(knownMessage))
	if err != nil {
		t.Fatal(err)
	}
	if string(line) != knownRecord {
		t.Fatalf("record = %q, want %q", line, knownRecord)
	}
}

func TestRoundTripBothDirections(t *testing.T) {
	secret := make([]byte, 48)
	rand.Read(secret)
	s, device := open(t, secret), rpc1device.Derive(secret)
	var last uint64
	nonces := map[string]bool{}
	for i, message := range []string{`{"id":1,"method":"a"}`, `{"id":2,"method":"b"}`, `{}`} {
		line, err := s.Encode([]byte(message))
		if err != nil {
			t.Fatal(err)
		}
		got, err := device.Open(strings.TrimSuffix(string(line), "\r\n"))
		if err != nil || got.Message != message || got.Seq <= last || nonces[got.Nonce] {
			t.Fatalf("record %d: %+v %v", i, got, err)
		}
		last, nonces[got.Nonce] = got.Seq, true
		if i == 0 && got.Seq != 1 {
			t.Fatalf("first sequence %d", got.Seq)
		}
		reply := `{"id":` + string(rune('1'+i)) + `,"code":0,"result":0}`
		for _, ending := range []string{"\r\n", "\n", ""} {
			s := open(t, secret)
			decoded, err := s.Decode([]byte(strings.TrimSuffix(device.ToClient(uint64(10+i), reply), "\r\n") + ending))
			if err != nil || string(decoded) != reply {
				t.Fatalf("decode %q: %q %v", ending, decoded, err)
			}
		}
	}
}

func TestDecodeRejects(t *testing.T) {
	secret := fixedSecret()
	device := rpc1device.Derive(secret)
	// 21 bytes of message make a 73-byte record: base64 padding with unused bits.
	valid := strings.TrimSuffix(device.ToClient(5, `{"Event":"PiStatus" }`), "\r\n")
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	last := len(valid) - 3
	noncanonical := valid[:last] + string(alphabet[strings.IndexByte(alphabet, valid[last])+1]) + valid[last+1:]
	record, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(valid, "rpc1:"))
	mutate := func(f func([]byte)) string {
		b := bytes.Clone(record)
		f(b)
		return "rpc1:" + base64.StdEncoding.EncodeToString(b)
	}
	other := bytes.Clone(secret)
	other[0] ^= 1
	for _, tc := range []struct {
		name, line string
		want       error
	}{
		{"plaintext", `{"Event":"PiStatus"}`, rpc1.ErrRecord},
		{"base64", "rpc1:!!!!", rpc1.ErrRecord},
		{"noncanonical", noncanonical, rpc1.ErrRecord},
		{"unpadded", strings.TrimRight(valid, "="), rpc1.ErrRecord},
		{"short", "rpc1:" + base64.StdEncoding.EncodeToString(record[:51]), rpc1.ErrRecord},
		{"session", mutate(func(b []byte) { b[0] ^= 1 }), rpc1.ErrSession},
		{"nonce-prefix", mutate(func(b []byte) { b[24] ^= 1 }), rpc1.ErrRecord},
		{"tag", mutate(func(b []byte) { b[len(b)-1] ^= 1 }), rpc1.ErrTag},
		{"ciphertext", mutate(func(b []byte) { b[40] ^= 1 }), rpc1.ErrTag},
		{"nonce-seq", mutate(func(b []byte) { b[35] ^= 2 }), rpc1.ErrRecord},
		{"both-seqs", mutate(func(b []byte) { b[23] ^= 2; b[35] ^= 2 }), rpc1.ErrTag},
		{"client-direction", strings.TrimSuffix(device.ToDevice(5, `{}`), "\r\n"), rpc1.ErrRecord},
		{"other-session", strings.TrimSuffix(rpc1device.Derive(other).ToClient(5, `{}`), "\r\n"), rpc1.ErrSession},
		{"nul", strings.TrimSuffix(device.ToClient(5, "{\x00}"), "\r\n"), rpc1.ErrRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := open(t, secret).Decode([]byte(tc.line)); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDecodeReplay(t *testing.T) {
	device := rpc1device.Derive(fixedSecret())
	s := open(t, fixedSecret())
	if _, err := s.Decode([]byte(device.ToClient(3, `{}`))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decode([]byte(device.ToClient(3, `{}`))); !errors.Is(err, rpc1.ErrReplay) {
		t.Fatalf("repeat: %v", err)
	}
	if _, err := s.Decode([]byte(device.ToClient(2, `{}`))); !errors.Is(err, rpc1.ErrReplay) {
		t.Fatalf("lower: %v", err)
	}
	// A record that fails authentication must not advance the watermark:
	// sequence 9 with a flipped tag bit, then 4 still decodes.
	record, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(device.ToClient(9, `{}`), rpc1.Prefix), "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	record[len(record)-1] ^= 1
	if _, err := s.Decode([]byte(rpc1.Prefix + base64.StdEncoding.EncodeToString(record))); !errors.Is(err, rpc1.ErrTag) {
		t.Fatalf("forged tag: %v", err)
	}
	if _, err := s.Decode([]byte(device.ToClient(4, `{}`))); err != nil {
		t.Fatalf("gap after a forgery: %v", err)
	}
}

// Records sealed with the right keys by a third implementation (Python's
// cryptography AESGCM) whose nonce does not repeat the header's sequence.
const (
	toClientSeq1  = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAAB/LZHuAAAAAAAAAABScpeLeO94QXnCuZibj2dk4Tq"
	toClientReuse = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAAC/LZHuAAAAAAAAAABScpGc9BJypv7xgC7OjjIOHii" // sequence 2, nonce of 1
	toClientAhead = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAAD/LZHuAAAAAAAAAAEx7lk5J8oI/fHx875ynVEXnYu" // sequence 3, nonce of 4
)

func TestDecodeNonceSequence(t *testing.T) {
	s := open(t, fixedSecret())
	if got, err := s.Decode([]byte(toClientSeq1)); err != nil || string(got) != `{}` {
		t.Fatalf("sequence 1: %q %v", got, err)
	}
	for _, line := range []string{toClientReuse, toClientAhead} {
		if _, err := s.Decode([]byte(line)); !errors.Is(err, rpc1.ErrRecord) {
			t.Fatalf("%s: %v", line, err)
		}
	}
}

func TestFingerprint(t *testing.T) {
	other := fixedSecret()
	other[47] ^= 1
	a, b, c := open(t, fixedSecret()), open(t, fixedSecret()), open(t, other)
	if a.Fingerprint() != b.Fingerprint() || a.Fingerprint() == c.Fingerprint() {
		t.Fatal("fingerprint does not follow the secret")
	}
}

// FuzzDecode feeds arbitrary lines to one session. A line that decodes must
// be a record the test-side encoder reproduces from its sequence and message.
func FuzzDecode(f *testing.F) {
	b, err := os.ReadFile("app_key.pem")
	if err != nil {
		f.Fatal(err)
	}
	public, err := rpc1device.PublicKey(b)
	if err != nil {
		f.Fatal(err)
	}
	data, err := rpc1device.Wrap(public, fixedSecret(), challenge)
	if err != nil {
		f.Fatal(err)
	}
	device := rpc1device.Derive(fixedSecret())
	for _, seed := range []string{"", "rpc1:", "rpc1:!!!!", knownRecord, toClientSeq1, toClientReuse, toClientAhead, device.ToClient(1, `{}`), device.ToClient(7, "{\x00}"), device.ToClient(1<<40, `{"Event":"PiStatus"}`) + "\r\n"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		s, err := rpc1.Open(data, challenge)
		if err != nil {
			t.Fatal(err)
		}
		message, err := s.Decode(line)
		if err != nil {
			return
		}
		record, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimRight(string(line), "\r\n"), rpc1.Prefix))
		seq := binary.BigEndian.Uint64(record[16:24])
		if again := device.ToClient(seq, string(message)); strings.TrimRight(again, "\r\n") != strings.TrimRight(string(line), "\r\n") {
			t.Fatalf("decoded %q as sequence %d %q, which encodes as %q", line, seq, message, again)
		}
	})
}

func TestLargestMessage(t *testing.T) {
	device := rpc1device.Derive(fixedSecret())
	s := open(t, fixedSecret())
	message := `"` + strings.Repeat("x", rpc1.MaxPlaintext-2) + `"`
	line := device.ToClient(1, message)
	if len(line) != rpc1.MaxLine {
		t.Fatalf("largest record line %d, MaxLine %d", len(line), rpc1.MaxLine)
	}
	if got, err := s.Decode([]byte(line)); err != nil || string(got) != message {
		t.Fatalf("largest: %v", err)
	}
	if _, err := s.Decode([]byte(device.ToClient(2, message+" "))); !errors.Is(err, rpc1.ErrRecord) {
		t.Fatalf("over the limit: %v", err)
	}
	if _, err := s.Encode([]byte(message + " ")); !errors.Is(err, rpc1.ErrMessage) {
		t.Fatalf("encode over the limit: %v", err)
	}
	for _, bad := range []string{"{}\r", "{}\n", "{\x00}"} {
		if _, err := s.Encode([]byte(bad)); !errors.Is(err, rpc1.ErrMessage) {
			t.Fatalf("encode %q: %v", bad, err)
		}
	}
}

func TestOpenRejects(t *testing.T) {
	secret := fixedSecret()
	public := appPublicKey(t)
	data, err := rpc1device.Wrap(public, secret, challenge)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := rpc1device.Wrap(&stranger.PublicKey, secret, challenge)
	if err != nil {
		t.Fatal(err)
	}
	short, err := rpc1device.Wrap(public, secret[:47], challenge)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string][2]string{
		"other-challenge": {data, "c3ludGhldGljLWNoYWxsZW5nZS0wMDAy"},
		"other-key":       {foreign, challenge},
		"short-secret":    {short, challenge},
		"not-base64":      {"%%%", challenge},
	} {
		if _, err := rpc1.Open(tc[0], tc[1]); !errors.Is(err, rpc1.ErrEnvelope) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
