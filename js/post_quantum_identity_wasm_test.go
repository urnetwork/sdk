//go:build js

// A post quantum identity row as a page reads it through the binding
// (jsPostQuantumIdentityRow): the key as a Uint8Array for the identicon, the
// canonical hash a copy takes, and the sdk's display and grouped forms (sdk
// f828a7a0), which the page draws rather than grouping the hash itself.
package main

import (
	"bytes"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk/v2026"
)

func TestPostQuantumIdentityWasmRowsCarryTheSdksHashForms(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	hash := sdk.PublicIdentityKeyHash(key)
	clientId := sdk.NewId()
	row := &sdk.PostQuantumIdentityRow{
		ClientId:      clientId,
		PublicKey:     key,
		PublicKeyHash: hash,
		DisplayHash:   "AAAA BBBB CCCC DDDD … YYYY ZZZZ",
		GroupedHash:   "AAAA BBBB CCCC DDDD EEEE FFFF YYYY ZZZZ",
	}
	value := jsPostQuantumIdentityRow(row)
	if value.Get("clientId").String() != clientId.String() || value.Get("publicKeyHash").String() != hash {
		t.Fatalf("the row reads client %q, hash %q", value.Get("clientId").String(), value.Get("publicKeyHash").String())
	}
	if value.Get("displayHash").String() != row.DisplayHash || value.Get("groupedHash").String() != row.GroupedHash {
		t.Fatalf("the row's display forms are %q and %q", value.Get("displayHash").String(), value.Get("groupedHash").String())
	}
	publicKey := value.Get("publicKey")
	if !publicKey.InstanceOf(js.Global().Get("Uint8Array")) || publicKey.Length() != len(key) {
		t.Fatal("the row's key is not a Uint8Array of the key's length")
	}
	copied := make([]byte, publicKey.Length())
	js.CopyBytesToGo(copied, publicKey)
	if !bytes.Equal(copied, key) {
		t.Fatal("the row's key differs from the identity key")
	}

	// the providers' rows, in order; no device own identity is null
	rows := sdk.NewPostQuantumIdentityRowList()
	rows.Add(row)
	rows.Add(&sdk.PostQuantumIdentityRow{ClientId: sdk.NewId(), PublicKey: key, PublicKeyHash: hash, DisplayHash: "d", GroupedHash: "g"})
	list := jsPostQuantumIdentityRowList(rows)
	if list.Length() != 2 || list.Index(0).Get("clientId").String() != clientId.String() || list.Index(1).Get("displayHash").String() != "d" {
		t.Fatal("the provider rows differ from the sdk's")
	}
	if !jsPostQuantumIdentityRow(nil).IsNull() || jsPostQuantumIdentityRowList(nil).Length() != 0 {
		t.Fatal("no identity is not null, or no rows is not empty")
	}
}
