//go:build !ios_extension && !js

package sdk

import (
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"os"
	"testing"
)

// The key that signs transactions, opened from a seed, is the one
// curve25519-voi opens: the same secret scalar and the same account. Its
// signature verifies under the check that sn/protocol holds to that library's
// verdicts, over what was signed and nothing else. The corpus is made by
// internal/subtensor/testdata/gen_parity_corpus.go.
func TestParityBittensorSigner(t *testing.T) {
	raw, err := os.ReadFile("internal/subtensor/testdata/sr25519-parity-corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Context string `json:"context"`
		Keys    []struct {
			MiniSecret string `json:"mini_secret"`
			Secret     string `json:"secret"`
			Public     string `json:"public"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Context != bittensorLocalKeySigningContext || len(corpus.Keys) < 20 {
		t.Fatalf("context %q, %d keys", corpus.Context, len(corpus.Keys))
	}
	// new payloads on every run; the logged seed repeats a failed one
	seed := rand.Uint64()
	t.Logf("parity seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	for _, row := range corpus.Keys {
		opened, err := bittensorSignerFromSeed([32]byte(mustConvertHex(t, row.MiniSecret)))
		if err != nil {
			t.Errorf("%s: %v", row.MiniSecret, err)
			continue
		}
		public := opened.PublicKey()
		if hex.EncodeToString(public[:]) != row.Public {
			t.Errorf("%s opens %x, want %s", row.MiniSecret, public, row.Public)
		}
		if scalar := opened.(*bittensorSigner).secret.Encode(); hex.EncodeToString(scalar[:]) != row.Secret {
			t.Errorf("%s is the secret %x, want %s", row.MiniSecret, scalar, row.Secret)
		}
		payload := make([]byte, 1+random.IntN(256))
		for i := range payload {
			payload[i] = byte(random.Uint32())
		}
		signature, err := opened.Sign(payload)
		if err != nil {
			t.Fatal(err)
		}
		if !convertVerifySr25519(t, public, payload, signature) {
			t.Errorf("%s: the signature does not verify over %x", row.MiniSecret, payload)
		}
		payload[random.IntN(len(payload))] ^= 1
		if convertVerifySr25519(t, public, payload, signature) {
			t.Errorf("%s: the signature verifies over another payload too", row.MiniSecret)
		}
	}
}
