//go:build js

package main

import (
	"syscall/js"

	"github.com/urnetwork/sdk/v2026"
)

// ── PostQuantumIdentityViewController ────────────────────────────────────────

// jsPostQuantumIdentityRow is one identity row of the post quantum identity
// screens (sdk PostQuantumIdentityRow), the device's own or a provider's:
// clientId, publicKey (a Uint8Array, which the identicon renders from),
// publicKeyHash (the canonical hash a copy takes), displayHash (the hash as a
// row shows it: the first 4 groups of 4, an ellipsis, the last 2) and
// groupedHash (every group, for a view made to read it out). Every app draws
// these forms rather than grouping the hash itself.
func jsPostQuantumIdentityRow(row *sdk.PostQuantumIdentityRow) js.Value {
	if row == nil {
		return js.Null()
	}
	publicKey := js.Global().Get("Uint8Array").New(len(row.PublicKey))
	js.CopyBytesToJS(publicKey, row.PublicKey)
	clientId := ""
	if row.ClientId != nil {
		clientId = row.ClientId.String()
	}
	return js.ValueOf(map[string]any{
		"clientId":      clientId,
		"publicKey":     publicKey,
		"publicKeyHash": row.PublicKeyHash,
		"displayHash":   row.DisplayHash,
		"groupedHash":   row.GroupedHash,
	})
}

func jsPostQuantumIdentityRowList(list *sdk.PostQuantumIdentityRowList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, jsPostQuantumIdentityRow(list.Get(i)))
		}
	}
	return js.ValueOf(out)
}

// jsPostQuantumIdentityViewController: getOwnIdentity (the device's own row,
// null while it has no identity key), getProviderIdentityRows (the providers
// with an established, identity-verified e2e session, in order) and a
// signal-only listener (re-read the rows on notify), with start / stop / close.
func jsPostQuantumIdentityViewController(
	vc *sdk.PostQuantumIdentityViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)
	m["getOwnIdentity"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsPostQuantumIdentityRow(vc.GetOwnIdentity())
	})
	m["getProviderIdentityRows"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsPostQuantumIdentityRowList(vc.GetProviderIdentityRows())
	})
	m["addPostQuantumIdentityListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddPostQuantumIdentityListener(&jsPostQuantumIdentityListener{cb}))
	})
	return js.ValueOf(m)
}

type jsPostQuantumIdentityListener struct{ cb js.Value }

func (self *jsPostQuantumIdentityListener) ProviderIdentitiesChanged() {
	self.cb.Invoke()
}
