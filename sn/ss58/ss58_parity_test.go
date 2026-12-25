package ss58

// Parity with vetted implementations: the base58 is mr-tron's and the checksum
// and the layout are built here from golang.org/x/crypto's blake2b. The sdk
// does not depend on go-subkey; the sn repository compares this package with
// it (ss58/ss58_parity_test.go there).

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/mr-tron/base58"
	"golang.org/x/crypto/blake2b"
)

// A seeded generator, so that a failure can be repeated: PARITY_SEED takes the
// seed a run logged.
func parityRand(t *testing.T) *rand.ChaCha8 {
	t.Helper()
	seed := [32]byte{}
	if text := os.Getenv("PARITY_SEED"); text != "" {
		if n, err := hex.Decode(seed[:], []byte(text)); err != nil || n != len(seed) {
			t.Fatalf("PARITY_SEED is not 32 bytes of hex: %v", err)
		}
	} else {
		for i := range seed {
			seed[i] = byte(rand.Uint32())
		}
	}
	t.Logf("PARITY_SEED=%x", seed)
	return rand.NewChaCha8(seed)
}

// The address of raw prefix bytes and a body under a valid checksum.
func referenceAddress(prefixAndBody []byte) string {
	sum := blake2b.Sum512(append([]byte("SS58PRE"), prefixAndBody...))
	return base58.Encode(append(bytes.Clone(prefixAndBody), sum[:2]...))
}

// The prefix bytes of the ss58 registry: one byte below 64; then the low
// byte's upper six bits under 01, and its lower two over the high byte.
func referencePrefix(prefix int) []byte {
	if prefix < 64 {
		return []byte{byte(prefix)}
	}
	return []byte{byte(64 + prefix%256/4), byte(prefix%4*64 + prefix/256)}
}

func TestEveryPrefixMatchesTheReference(t *testing.T) {
	source := parityRand(t)
	for prefix := range 16384 {
		var key [32]byte
		source.Read(key[:])
		want := referenceAddress(append(referencePrefix(prefix), key[:]...))
		if got, err := Encode(key, uint16(prefix)); err != nil || got != want {
			t.Fatalf("%x under prefix %d is %q, %v, want %q", key, prefix, got, err, want)
		}
		gotKey, gotPrefix, err := Decode(want)
		if err != nil || gotKey != key || gotPrefix != uint16(prefix) {
			t.Fatalf("%q decodes to %x prefix %d, %v, want %x prefix %d", want, gotKey, gotPrefix, err, key, prefix)
		}
	}
	for _, prefix := range []uint16{16384, 65535} {
		if got, err := Encode([32]byte{1}, prefix); err == nil {
			t.Errorf("prefix %d, past the format, gave %q", prefix, got)
		}
	}
}

// A valid checksum does not make an address of another length or of a lead byte
// outside the format, and no change to an address leaves its checksum valid.
func TestMalformedAddressesAreRefused(t *testing.T) {
	source := parityRand(t)
	for length := range 48 {
		for lead := range 256 {
			raw := make([]byte, length)
			source.Read(raw)
			if 0 < length {
				raw[0] = byte(lead)
			}
			if length == 33 && lead < 64 {
				continue
			}
			if length == 34 && 64 <= lead && lead < 128 {
				// a prefix below 64 has no two-byte form here
				raw[0], raw[1] = byte(64+lead%16), raw[1]&0xc0
			}
			if key, prefix, err := Decode(referenceAddress(raw)); err == nil {
				t.Fatalf("%d bytes with lead byte %d decode to %x prefix %d", length, lead, key, prefix)
			}
		}
	}
	// a changed bit is refused unless the changed bytes match the checksum by
	// chance, which the reference decides too
	for range 2000 {
		var key [32]byte
		source.Read(key[:])
		raw, err := base58.Decode(referenceAddress(append([]byte{42}, key[:]...)))
		if err != nil {
			t.Fatal(err)
		}
		bit := source.Uint64() % uint64(8*len(raw))
		raw[bit/8] ^= 1 << (bit % 8)
		changed := base58.Encode(raw)
		if got, prefix, err := Decode(changed); err == nil && changed != referenceAddress(raw[:33]) {
			t.Fatalf("bit %d of %x changed decodes to %x prefix %d", bit, key, got, prefix)
		}
	}
}

func TestBase58MatchesMrTron(t *testing.T) {
	source := parityRand(t)
	for range 20 {
		for length := 1; length <= 80; length += 1 {
			data := make([]byte, length)
			source.Read(data)
			clear(data[:source.Uint64()%uint64(length+1)])
			text := base58.Encode(data)
			if got := base58Encode(data); got != text {
				t.Fatalf("%x encodes to %q, mr-tron %q", data, got, text)
			}
			if got, err := base58Decode(text); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%q decodes to %x, %v, want %x", text, got, err, data)
			}
		}
	}
	for character := range 256 {
		text := "2" + string([]byte{byte(character)}) + "3"
		want, wantErr := base58.Decode(text)
		got, err := base58Decode(text)
		if (err == nil) != (wantErr == nil) || err == nil && !bytes.Equal(got, want) {
			t.Fatalf("%q decodes to %x, %v; mr-tron %x, %v", text, got, err, want, wantErr)
		}
	}
}

// Replays go-subkey's ss58 and mr-tron's base58 answers
// (testdata/address_vectors.json), which the sn repository makes
// (ss58/testdata there); copied unchanged.
func TestAddressVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/address_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := []struct {
		Kind string   `json:"kind"`
		In   []string `json:"in"`
		Out  []string `json:"out"`
	}{}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	kindCounts := map[string]int{}
	for _, vector := range vectors {
		kindCounts[vector.Kind] += 1
		got := []string{"refused"}
		switch vector.Kind {
		case "ss58":
			key, err := hex.DecodeString(vector.In[0])
			if err != nil || len(key) != 32 {
				t.Fatalf("key %q: %v", vector.In[0], err)
			}
			prefix, err := strconv.ParseUint(vector.In[1], 10, 16)
			if err != nil {
				t.Fatal(err)
			}
			if address, err := Encode([32]byte(key), uint16(prefix)); err == nil {
				got = []string{address}
			}
		case "ss58decode":
			if key, prefix, err := Decode(vector.In[0]); err == nil {
				got = []string{hex.EncodeToString(key[:]), strconv.Itoa(int(prefix))}
			}
		case "base58":
			data, err := hex.DecodeString(vector.In[0])
			if err != nil {
				t.Fatal(err)
			}
			got = []string{base58Encode(data)}
		case "base58decode":
			if data, err := base58Decode(vector.In[0]); err == nil {
				got = []string{hex.EncodeToString(data)}
			}
		default:
			t.Fatalf("unknown kind %q", vector.Kind)
		}
		if !slices.Equal(got, vector.Out) {
			t.Errorf("%s %q gives %q, want %q", vector.Kind, vector.In, got, vector.Out)
		}
	}
	if len(kindCounts) != 4 {
		t.Fatalf("the vectors hold %v", kindCounts)
	}
}
