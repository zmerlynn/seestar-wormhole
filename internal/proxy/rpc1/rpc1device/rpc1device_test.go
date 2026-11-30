package rpc1device

import "testing"

// Client records sealed with the right keys by a third implementation
// (Python's cryptography AESGCM); the last two have a nonce that does not
// repeat the header's sequence.
const (
	toDeviceSeq1  = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAABYIarFgAAAAAAAAABzwzihqdQe8OFK5/fKNqeVyUd"
	toDeviceReuse = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAACYIarFgAAAAAAAAABzwwm0K63wyFFLduRO5iAs9xM" // sequence 2, nonce of 1
	toDeviceAhead = "rpc1:AAECAwQFBgcICQoLDA0ODwAAAAAAAAADYIarFgAAAAAAAAAEjtz8in2Wt4fWxvymU8dytCol" // sequence 3, nonce of 4
)

func TestOpenNonceSequence(t *testing.T) {
	secret := make([]byte, 48)
	for i := range secret {
		secret[i] = byte(i)
	}
	keys := Derive(secret)
	if got, err := keys.Open(toDeviceSeq1); err != nil || got.Seq != 1 || got.Message != `{}` {
		t.Fatalf("sequence 1: %+v %v", got, err)
	}
	for _, line := range []string{toDeviceReuse, toDeviceAhead} {
		if _, err := keys.Open(line); err == nil || err.Error() != "nonce sequence" {
			t.Fatalf("%s: %v", line, err)
		}
	}
}
