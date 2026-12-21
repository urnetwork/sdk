//go:build !ios_extension

package sdk

import (
	"context"
	"strings"
	"testing"
)

// The identity rows carry the canonical hash in the forms the screens show, one
// rule for every app (owner 2026-12-08: "Fix now, through the SDK"). Each app
// grouped the hash itself, and Windows Settings grouped each provider's raw
// public key instead of its hash, so the identities it listed could not be
// compared with another device's.

// A post quantum identity device: the own key and client id, and the
// providers. Everything else panics.
type testing_postQuantumIdentityDevice struct {
	Device
	clientId           *Id
	publicKey          []byte
	providerIdentities *ProviderIdentityList
}

func (self *testing_postQuantumIdentityDevice) GetClientId() *Id {
	return self.clientId
}

func (self *testing_postQuantumIdentityDevice) GetPublicIdentityKey() []byte {
	return self.publicKey
}

func (self *testing_postQuantumIdentityDevice) GetPublicIdentityKeyHash() string {
	if len(self.publicKey) == 0 {
		return ""
	}
	return PublicIdentityKeyHash(self.publicKey)
}

func (self *testing_postQuantumIdentityDevice) GetProviderIdentities() *ProviderIdentityList {
	return self.providerIdentities
}

// the golden key of TestPublicIdentityKeyHash, 0x00..0x1f
func testing_identityKey(first byte) []byte {
	publicKey := make([]byte, 32)
	for i := range publicKey {
		publicKey[i] = first + byte(i)
	}
	return publicKey
}

func TestPostQuantumIdentityRowHashForms(t *testing.T) {
	publicKey := testing_identityKey(0)
	clientId := NewId()
	row := newPostQuantumIdentityRow(clientId, publicKey)

	const hash = "MMG42KLGYQZWNEISKRELXMS3J72BFJE4OMW3FSFLYG4FQG6XCDOQ"
	if row.PublicKeyHash != hash {
		t.Fatalf("hash = %q, want the canonical %q", row.PublicKeyHash, hash)
	}
	if want := "MMG4 2KLG YQZW NEIS … QG6X CDOQ"; row.DisplayHash != want {
		t.Fatalf("display hash = %q, want %q", row.DisplayHash, want)
	}
	if want := "MMG4 2KLG YQZW NEIS KREL XMS3 J72B FJE4 OMW3 FSFL YG4F QG6X CDOQ"; row.GroupedHash != want {
		t.Fatalf("grouped hash = %q, want %q", row.GroupedHash, want)
	}
	if row.ClientId != clientId || string(row.PublicKey) != string(publicKey) {
		t.Fatal("the row does not carry its client id and key")
	}
	// both forms are the canonical hash, grouped: what Windows Settings
	// grouped was the provider's raw key
	if strings.ReplaceAll(row.GroupedHash, " ", "") != hash {
		t.Fatal("the grouped hash is not the canonical hash")
	}
}

func TestPostQuantumIdentityViewControllerRows(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	providerIdentities := NewProviderIdentityList()
	providerA := &ProviderIdentity{ClientId: NewId(), PublicKey: testing_identityKey(1)}
	providerB := &ProviderIdentity{ClientId: NewId(), PublicKey: testing_identityKey(2)}
	providerIdentities.Add(providerA)
	// no key, and no client id: nothing to show
	providerIdentities.Add(&ProviderIdentity{ClientId: NewId()})
	providerIdentities.Add(&ProviderIdentity{PublicKey: testing_identityKey(3)})
	providerIdentities.Add(providerB)
	device := &testing_postQuantumIdentityDevice{
		clientId:           NewId(),
		publicKey:          testing_identityKey(0),
		providerIdentities: providerIdentities,
	}
	vc := newPostQuantumIdentityViewController(ctx, device)

	own := vc.GetOwnIdentity()
	if own == nil {
		t.Fatal("no own identity")
	}
	if own.ClientId != device.clientId || own.PublicKeyHash != PublicIdentityKeyHash(device.publicKey) {
		t.Fatalf("own identity = %+v", own)
	}
	if own.PublicKeyHash != vc.GetPublicIdentityKeyHash() {
		t.Fatal("the own row's hash is not the controller's hash")
	}

	rows := vc.GetProviderIdentityRows()
	if rows.Len() != 2 {
		t.Fatalf("rows = %d, want the 2 providers with a client id and a key", rows.Len())
	}
	for i, provider := range []*ProviderIdentity{providerA, providerB} {
		row := rows.Get(i)
		expected := newPostQuantumIdentityRow(provider.ClientId, provider.PublicKey)
		if row.ClientId != provider.ClientId || row.PublicKeyHash != provider.GetPublicKeyHash() ||
			row.DisplayHash != expected.DisplayHash || row.GroupedHash != expected.GroupedHash {
			t.Errorf("row %d = %+v, want %+v", i, row, expected)
		}
	}

	// no identity key yet: no own row, and a device with no providers lists none
	device.publicKey = nil
	device.providerIdentities = nil
	if vc.GetOwnIdentity() != nil {
		t.Fatal("an own identity without a key")
	}
	if rows := vc.GetProviderIdentityRows(); rows == nil || rows.Len() != 0 {
		t.Fatal("rows without providers are not an empty list")
	}
}

// A provider row shows the post-quantum key its session checked, by the hash
// the platform lists, in the canonical encoding and the same groupings, apart
// from the Ed25519 key's hash. A provider checked with Ed25519 alone shows
// none (G1: the rows showed only the Ed25519 hash).
func TestPostQuantumIdentityRowsShowTheCheckedPostQuantumKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	listedHash := testing_identityKey(0)
	hybrid := &ProviderIdentity{ClientId: NewId(), PublicKey: testing_identityKey(1), PostQuantumVerified: true, PostQuantumKeyHash: listedHash}
	classical := &ProviderIdentity{ClientId: NewId(), PublicKey: testing_identityKey(2)}
	providerIdentities := NewProviderIdentityList()
	providerIdentities.Add(hybrid)
	providerIdentities.Add(classical)
	vc := newPostQuantumIdentityViewController(ctx, &testing_postQuantumIdentityDevice{
		clientId:           NewId(),
		publicKey:          testing_identityKey(3),
		providerIdentities: providerIdentities,
	})

	rows := vc.GetProviderIdentityRows()
	if rows.Len() != 2 {
		t.Fatalf("rows = %d", rows.Len())
	}
	hybridRow, classicalRow := rows.Get(0), rows.Get(1)
	// the listed hash is encoded as it is, not hashed again
	const encoded = "AAAQEAYEAUDAOCAJBIFQYDIOB4IBCEQTCQKRMFYYDENBWHA5DYPQ"
	if !hybridRow.PostQuantumVerified || hybridRow.PostQuantumKeyHash != encoded ||
		hybridRow.PostQuantumDisplayHash != "AAAQ EAYE AUDA OCAJ … WHA5 DYPQ" ||
		strings.ReplaceAll(hybridRow.PostQuantumGroupedHash, " ", "") != encoded {
		t.Fatalf("hybrid row %+v", hybridRow)
	}
	if hybridRow.PublicKeyHash != hybrid.GetPublicKeyHash() || hybridRow.PostQuantumKeyHash == hybridRow.PublicKeyHash {
		t.Fatal("the post-quantum hash replaced or equals the Ed25519 key's hash")
	}
	if classicalRow.PostQuantumVerified || classicalRow.PostQuantumKeyHash != "" || classicalRow.PostQuantumDisplayHash != "" {
		t.Fatalf("classical row %+v", classicalRow)
	}
	if own := vc.GetOwnIdentity(); own.PostQuantumVerified || own.PostQuantumKeyHash != "" {
		t.Fatalf("own row %+v", own)
	}

	// the remote device carries both fields over rpc
	rpc := newProviderIdentityRpc(hybrid).toProviderIdentity()
	if !rpc.PostQuantumVerified || string(rpc.PostQuantumKeyHash) != string(listedHash) {
		t.Fatalf("rpc round trip %+v", rpc)
	}
}
