package sdk

import (
	"bytes"
	"math/big"
	"math/rand/v2"
	"slices"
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

// base58EncodeDigitByDigit is the encoder as it was, with a number of its own for
// each digit.
func base58EncodeDigitByDigit(b []byte) string {
	x := new(big.Int)
	x.SetBytes(b)

	answer := make([]byte, 0, len(b)*136/100)
	for x.Cmp(base58BigZero) > 0 {
		mod := new(big.Int)
		x.DivMod(x, base58BigRadix, mod)
		answer = append(answer, base58Alphabet[mod.Int64()])
	}
	for _, i := range b {
		if i != 0 {
			break
		}
		answer = append(answer, base58AlphabetIdx0)
	}
	slices.Reverse(answer)
	return string(answer)
}

// The encoder writes what it wrote with a number for each digit: nothing, keys
// with each count of leading zeros, only zeros, and input far longer than a key.
func TestBase58EncodeWritesWhatItWrote(t *testing.T) {
	inputs := [][]byte{nil, {}}
	for zeroCount := range 33 {
		key := bytes.Repeat([]byte{0xa7}, 32)
		clear(key[:zeroCount])
		inputs = append(inputs, key, make([]byte, zeroCount))
	}
	for _, length := range []int{64, 101, 1024, 4096} {
		data := make([]byte, length)
		for i := range data {
			data[i] = byte(i*i + length)
		}
		inputs = append(inputs, data, append(make([]byte, 40), data...))
	}
	for _, input := range inputs {
		if got, want := base58Encode(input), base58EncodeDigitByDigit(input); got != want {
			t.Errorf("%x encodes to %q, and encoded to %q", input, got, want)
		}
	}
}

// An encode takes one number for all digits, not one for each, so it makes fewer
// objects than half its digits.
func TestBase58EncodeAllocatesNothingForEachDigit(t *testing.T) {
	for _, first := range []byte{0x01, 0x7f, 0xff} {
		publicKey := bytes.Repeat([]byte{first}, 32)
		digitCount := len(base58Encode(publicKey))
		allocations := testing.AllocsPerRun(100, func() {
			base58Encode(publicKey)
		})
		t.Logf("%d digits: %.0f objects", digitCount, allocations)
		if float64(digitCount)/2 <= allocations {
			t.Errorf("the encode of %d digits makes %.0f objects", digitCount, allocations)
		}
	}
}
