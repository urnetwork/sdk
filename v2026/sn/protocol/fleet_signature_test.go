// The checks of fleet_signature.go, under its build constraint: the tunnel
// extension and the browser build leave the signature checks out, so these
// tests go with them.

//go:build !ios_extension && !js

package protocol

import (
	"crypto/ed25519"
	"encoding/hex"
	"testing"

	"github.com/ChainSafe/go-schnorrkel"
)

func testingSr25519Sign(t *testing.T, seed [32]byte, message []byte) ([]byte, [32]byte) {
	t.Helper()
	mini, err := schnorrkel.NewMiniSecretKeyFromRaw(seed)
	if err != nil {
		t.Fatal(err)
	}
	secret := mini.ExpandEd25519()
	signature, err := secret.Sign(schnorrkel.NewSigningContext([]byte("substrate"), message))
	if err != nil {
		t.Fatal(err)
	}
	encoded := signature.Encode()
	public, err := secret.Public()
	if err != nil {
		t.Fatal(err)
	}
	return encoded[:], public.Encode()
}

// The forms the server's wallet check takes, and only over the exact text.
func TestVerifyWalletSignatureForms(t *testing.T) {
	seed := [32]byte{1, 2, 3}
	text := "the text"
	wrapped, public := testingSr25519Sign(t, seed, []byte("<Bytes>"+text+"</Bytes>"))
	bare, _ := testingSr25519Sign(t, seed, []byte(text))
	if !VerifyWalletSignature(public, text, wrapped) {
		t.Fatal("sr25519 over the wrapped text")
	}
	if !VerifyWalletSignature(public, text, bare) {
		t.Fatal("sr25519 over the bare text")
	}
	if VerifyWalletSignature(public, "other text", wrapped) {
		t.Fatal("sr25519 verified over other text")
	}
	_, other := testingSr25519Sign(t, [32]byte{9}, []byte(text))
	if VerifyWalletSignature(other, text, wrapped) {
		t.Fatal("sr25519 verified for another key")
	}
	if VerifyWalletSignature(public, text, wrapped[:63]) {
		t.Fatal("short signature verified")
	}

	edPrivate := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	var edPublic [32]byte
	copy(edPublic[:], edPrivate.Public().(ed25519.PublicKey))
	if !VerifyWalletSignature(edPublic, text, ed25519.Sign(edPrivate, []byte("<Bytes>"+text+"</Bytes>"))) {
		t.Fatal("ed25519 over the wrapped text")
	}
	if !VerifyWalletSignature(edPublic, text, ed25519.Sign(edPrivate, []byte(text))) {
		t.Fatal("ed25519 over the bare text")
	}
	if VerifyWalletSignature(edPublic, "other", ed25519.Sign(edPrivate, []byte(text))) {
		t.Fatal("ed25519 verified over other text")
	}
}

// A coldkey's signature on a consent, or on any other text, is never an authorization.
func TestVerifyFleetHotkeyAuthorizationNeedsItsOwnSignature(t *testing.T) {
	seed := [32]byte{1}
	_, coldkey := testingSr25519Sign(t, seed, []byte("x"))
	authorization := testingFleetAuthorization()
	authorization.Coldkey = coldkey
	message, err := authorization.Message()
	if err != nil {
		t.Fatal(err)
	}
	signature, _ := testingSr25519Sign(t, seed, []byte("<Bytes>"+message+"</Bytes>"))
	if verified, err := VerifyFleetHotkeyAuthorization(message, signature); err != nil || verified.Hotkey != authorization.Hotkey {
		t.Fatalf("own signature: %v", err)
	}
	other, _ := testingSr25519Sign(t, seed, []byte("<Bytes>Approve URnetwork network wallet mapping\n{}</Bytes>"))
	if _, err := VerifyFleetHotkeyAuthorization(message, other); err == nil {
		t.Fatal("a signature over other text verified as an authorization")
	}
	stranger, _ := testingSr25519Sign(t, [32]byte{2}, []byte("<Bytes>"+message+"</Bytes>"))
	if _, err := VerifyFleetHotkeyAuthorization(message, stranger); err == nil {
		t.Fatal("another key's signature verified")
	}
}

// //Alice's seed gives //Alice's account, so a hotkey here is the same account in
// subkey, btcli and wallets.
func TestFleetHotkeyPublicKeyVector(t *testing.T) {
	var seed [32]byte
	copy(seed[:], testingHexBytes("e5be9a5092b81bca64be81d212e7f2f9eba183bb7a90954f7b76361f6edb5c0a"))
	public, err := FleetHotkeyPublicKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(public[:]) != "d43593c715fdd31c61141abd04a99fd6822c8558854ccde39a5684e7a56da27d" {
		t.Fatalf("public %x", public)
	}
	if _, err := FleetHotkeyPublicKey([32]byte{}); err == nil {
		t.Fatal("an empty seed made a hotkey")
	}
}

func TestFleetBindingSignedByHotkeyVerifies(t *testing.T) {
	seed := [32]byte{7}
	public, err := FleetHotkeyPublicKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	manifest := testingFleetManifest()
	manifest.Hotkey = public
	binding, err := manifest.Binding(manifest.Members[0], 5, 16)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := SignFleetBindingWithHotkey(seed, binding)
	if err != nil {
		t.Fatal(err)
	}
	if !binding.VerifyHotkey(signature) {
		t.Fatal("the hotkey's signature does not verify")
	}
	other := binding
	other.ValidToEpoch = 15
	if other.VerifyHotkey(signature) {
		t.Fatal("the signature verified over another binding")
	}
	stranger := binding
	stranger.Hotkey[0] ^= 1
	if stranger.VerifyHotkey(signature) {
		t.Fatal("the signature verified for another hotkey")
	}
}
