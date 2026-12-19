package sdk

import (
	"bytes"
	"math/rand/v2"
	"testing"

	mrtron "github.com/mr-tron/base58"
)

// base58Golden are the standard Bitcoin/Solana base58 vectors plus the
// leading-zero cases. They pin the alphabet and leading-zero handling so a
// future edit cannot silently change the wallet-connect wire encoding.
var base58Golden = []struct {
	decoded []byte
	encoded string
}{
	{[]byte{}, ""},
	{[]byte{0x00}, "1"},
	{[]byte{0x00, 0x00}, "11"},
	{[]byte{0x61}, "2g"},
	{[]byte{0x62, 0x62, 0x62}, "a3gV"},
	{[]byte{0x51, 0x6b, 0x6f, 0xcd, 0x0f}, "ABnLTmg"},
	{[]byte{0x00, 0x00, 0x28, 0x7f, 0xb4, 0xcd}, "11233QC4"},
}

func TestBase58EncodeDecodeGolden(t *testing.T) {
	for _, g := range base58Golden {
		if got := base58Encode(g.decoded); got != g.encoded {
			t.Errorf("base58Encode(%x) = %q, want %q", g.decoded, got, g.encoded)
		}
		if got := base58Decode(g.encoded); !bytes.Equal(got, g.decoded) {
			t.Errorf("base58Decode(%q) = %x, want %x", g.encoded, got, g.decoded)
		}
	}
}

func TestBase58RoundTrip(t *testing.T) {
	cases := [][]byte{
		{},
		{0x00},
		{0x00, 0x00, 0x00},
		{0xff},
		{0xff, 0xff, 0xff, 0xff},
		{0x00, 0x01, 0x02, 0x03, 0xfe, 0xff},
		[]byte("the quick brown fox"),
	}
	for _, c := range cases {
		if got := base58Decode(base58Encode(c)); !bytes.Equal(got, c) {
			t.Errorf("round trip %x -> %q -> %x", c, base58Encode(c), got)
		}
	}
}

// TestBase58InvalidReturnsEmptyNonNil pins the contract quirk: any invalid
// character yields an empty, non-nil slice (len 0), never an error, never nil.
// DecodeBase58 relies on len(result) == 0 to detect bad input.
func TestBase58InvalidReturnsEmptyNonNil(t *testing.T) {
	// 0, O, I, l are deliberately not in the base58 alphabet
	for _, s := range []string{"0", "O", "I", "l", "hello world!", "abc+def"} {
		got := base58Decode(s)
		if got == nil {
			t.Errorf("base58Decode(%q) = nil, want empty non-nil slice", s)
		}
		if len(got) != 0 {
			t.Errorf("base58Decode(%q) = %x, want empty slice", s, got)
		}
	}
}

// TestBase58MatchesMrTron compares both directions with mr-tron's base58, over
// random bytes of every length to 100 with any count of leading zero bytes, and
// every character in and out of the alphabet. An invalid character is an empty
// slice here and an error there.
func TestBase58MatchesMrTron(t *testing.T) {
	seed := [32]byte{}
	for i := range seed {
		seed[i] = byte(rand.Uint32())
	}
	// logged, so that a failure can be repeated
	t.Logf("seed %x", seed)
	source := rand.NewChaCha8(seed)
	for range 20 {
		for length := 1; length <= 100; length += 1 {
			data := make([]byte, length)
			source.Read(data)
			clear(data[:source.Uint64()%uint64(length+1)])
			text := mrtron.Encode(data)
			if got := base58Encode(data); got != text {
				t.Fatalf("%x encodes to %q, mr-tron %q", data, got, text)
			}
			if got := base58Decode(text); !bytes.Equal(got, data) {
				t.Fatalf("%q decodes to %x, want %x", text, got, data)
			}
		}
	}
	for character := range 256 {
		for _, text := range []string{string([]byte{byte(character)}), "2" + string([]byte{byte(character)}) + "3"} {
			want, err := mrtron.Decode(text)
			if err != nil {
				want = []byte{}
			}
			if got := base58Decode(text); got == nil || !bytes.Equal(got, want) {
				t.Fatalf("%q decodes to %x, mr-tron %x, %v", text, got, want, err)
			}
		}
	}
}
