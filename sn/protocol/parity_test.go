//go:build !ios_extension && !js

package protocol

// Parity of the fleet consents with a corpus the sn repository computes with
// go-ethereum's keccak256 and curve25519-voi, neither of which this module
// links (sn/protocol/parity_corpus_test.go; the file is copied unchanged). The
// sn repository also runs this package against both on random inputs.
// signature_parity_test.go covers the wallet signature check.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

const parityCorpusPath = "testdata/fleet_consent_parity_corpus.json"

// A byte field of the corpus, in hex.
type parityBytes []byte

func (self *parityBytes) UnmarshalText(text []byte) error {
	data, err := hex.DecodeString(string(text))
	*self = data
	return err
}

type parityCorpus struct {
	Bindings []struct {
		ChainId         uint64      `json:"chain_id"`
		Netuid          uint16      `json:"netuid"`
		Coordinator     parityBytes `json:"coordinator"`
		FleetId         parityBytes `json:"fleet_id"`
		HotkeySeed      parityBytes `json:"hotkey_seed"`
		Hotkey          parityBytes `json:"hotkey"`
		ClientId        parityBytes `json:"client_id"`
		ClientSeed      parityBytes `json:"client_seed"`
		ClientKey       parityBytes `json:"client_key"`
		Generation      uint64      `json:"generation"`
		ValidFromEpoch  uint64      `json:"valid_from_epoch"`
		ValidToEpoch    uint64      `json:"valid_to_epoch"`
		CommitmentHash  parityBytes `json:"commitment_hash"`
		Payload         parityBytes `json:"payload"`
		Digest          parityBytes `json:"digest"`
		ClientSignature parityBytes `json:"client_signature"`
		HotkeySignature parityBytes `json:"hotkey_signature"`
	} `json:"bindings"`
	Revokes []struct {
		ChainId         uint64      `json:"chain_id"`
		Netuid          uint16      `json:"netuid"`
		Coordinator     parityBytes `json:"coordinator"`
		ClientId        parityBytes `json:"client_id"`
		ClientSeed      parityBytes `json:"client_seed"`
		Generation      uint64      `json:"generation"`
		EffectiveEpoch  uint64      `json:"effective_epoch"`
		Payload         parityBytes `json:"payload"`
		Digest          parityBytes `json:"digest"`
		ClientSignature parityBytes `json:"client_signature"`
	} `json:"revokes"`
}

func loadParityCorpus(t *testing.T) *parityCorpus {
	t.Helper()
	raw, err := os.ReadFile(parityCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	corpus := &parityCorpus{}
	if err := decoder.Decode(corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Bindings) == 0 || len(corpus.Revokes) == 0 {
		t.Fatalf("%s lacks a section", parityCorpusPath)
	}
	return corpus
}

// Copies with one bit changed in the first, middle and last byte, and two of
// the wrong length.
func parityChangedBytes(data []byte) [][]byte {
	changed := [][]byte{}
	for _, i := range []int{0, len(data) / 2, len(data) - 1} {
		for _, bit := range []byte{0x01, 0x80} {
			c := bytes.Clone(data)
			c[i] ^= bit
			changed = append(changed, c)
		}
	}
	return append(changed, data[:len(data)-1], nil)
}

func TestParityFleetBindings(t *testing.T) {
	for i, c := range loadParityCorpus(t).Bindings {
		binding := FleetBinding{
			ChainID: c.ChainId, Netuid: c.Netuid, Coordinator: [20]byte(c.Coordinator), FleetID: [32]byte(c.FleetId), Hotkey: [32]byte(c.Hotkey),
			ClientID: [16]byte(c.ClientId), ClientKey: [32]byte(c.ClientKey), Generation: c.Generation, ValidFromEpoch: c.ValidFromEpoch,
			ValidToEpoch: c.ValidToEpoch, CommitmentHash: [32]byte(c.CommitmentHash),
		}
		if payload, err := binding.Payload(); err != nil || !bytes.Equal(payload, c.Payload) {
			t.Fatalf("binding %d: payload %x, %v; corpus %x", i, payload, err, c.Payload)
		}
		if digest, err := binding.Digest(); err != nil || !bytes.Equal(digest[:], c.Digest) {
			t.Fatalf("binding %d: digest %x, %v; corpus %x", i, digest, err, c.Digest)
		}
		if signature, err := binding.SignClient(ed25519.NewKeyFromSeed(c.ClientSeed)); err != nil || !bytes.Equal(signature, c.ClientSignature) {
			t.Fatalf("binding %d: client signature %x, %v; corpus %x", i, signature, err, c.ClientSignature)
		}
		if hotkey, err := FleetHotkeyPublicKey([32]byte(c.HotkeySeed)); err != nil || hotkey != binding.Hotkey {
			t.Fatalf("binding %d: hotkey %x, %v; corpus %x", i, hotkey, err, c.Hotkey)
		}
		if !binding.VerifyClient(c.ClientSignature) || !binding.VerifyHotkey(c.HotkeySignature) {
			t.Fatalf("binding %d: a corpus signature is refused", i)
		}
		for _, changed := range parityChangedBytes(c.ClientSignature) {
			if binding.VerifyClient(changed) {
				t.Fatalf("binding %d: changed client signature %x verifies", i, changed)
			}
		}
		for _, changed := range parityChangedBytes(c.HotkeySignature) {
			if binding.VerifyHotkey(changed) {
				t.Fatalf("binding %d: changed hotkey signature %x verifies", i, changed)
			}
		}
	}
}

func TestParityFleetRevokes(t *testing.T) {
	for i, c := range loadParityCorpus(t).Revokes {
		revoke := FleetRevoke{
			ChainID: c.ChainId, Netuid: c.Netuid, Coordinator: [20]byte(c.Coordinator), ClientID: [16]byte(c.ClientId),
			Generation: c.Generation, EffectiveEpoch: c.EffectiveEpoch,
		}
		key := ed25519.NewKeyFromSeed(c.ClientSeed)
		if payload, err := revoke.Payload(); err != nil || !bytes.Equal(payload, c.Payload) {
			t.Fatalf("revoke %d: payload %x, %v; corpus %x", i, payload, err, c.Payload)
		}
		if digest, err := revoke.Digest(); err != nil || !bytes.Equal(digest[:], c.Digest) {
			t.Fatalf("revoke %d: digest %x, %v; corpus %x", i, digest, err, c.Digest)
		}
		if signature, err := revoke.SignClient(key); err != nil || !bytes.Equal(signature, c.ClientSignature) {
			t.Fatalf("revoke %d: signature %x, %v; corpus %x", i, signature, err, c.ClientSignature)
		}
		if !revoke.VerifyClient(key.Public().(ed25519.PublicKey), c.ClientSignature) {
			t.Fatalf("revoke %d: the corpus signature is refused", i)
		}
		for _, changed := range parityChangedBytes(c.ClientSignature) {
			if revoke.VerifyClient(key.Public().(ed25519.PublicKey), changed) {
				t.Fatalf("revoke %d: changed signature %x verifies", i, changed)
			}
		}
	}
}
