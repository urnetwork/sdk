//go:build js

package main

import (
	"syscall/js"

	"github.com/urnetwork/sdk/v2026"
)

// NewReferralCodeEntry(apiUrl, platformUrl) opens the sign-up form's optional
// referral code field (sdk ReferralCodeEntry) over the network space api with
// no session, as each app's create forms open it, so ur.io's create forms draw
// the apps' rule: the code as the server reads it, the verdict of its check
// (unchecked, checking, valid, invalid, capped or check_failed) and the code
// network create carries. The result has getSnapshot / addListener / setCode /
// checkNow / close; close() releases it.
func NewReferralCodeEntry(this js.Value, args []js.Value) any {
	if len(args) < 2 {
		return js.ValueOf(map[string]any{
			"error": "apiUrl and platformUrl are required",
		})
	}
	networkSpace := sdk.NewUrlsNetworkSpace(args[0].String(), args[1].String())
	entry := sdk.NewReferralCodeEntry(networkSpace.GetApi())
	return jsReferralCodeEntry(entry, func() {
		entry.Close()
		networkSpace.Close()
	})
}

func jsReferralCodeEntry(entry *sdk.ReferralCodeEntry, closeEntry func()) js.Value {
	m := map[string]any{}
	m["close"] = jsViewControllerClose(closeEntry)
	// the field through its json tags: code (as the server reads it, "" for
	// an empty field), verdict, and create_code (the code network create
	// carries, "" for none)
	m["getSnapshot"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(entry.GetSnapshot())
	})
	// each change, coalesced; a listener added later hears only later changes
	m["addListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(entry.AddListener(&jsReferralCodeEntryListener{cb}))
	})
	// each edit of the field: the code is checked once it is left unedited
	// for the check delay
	m["setCode"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		entry.SetCode(stringArg(args, 0))
		return js.Null()
	})
	// checks the code at once (the form's Enter or submit)
	m["checkNow"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		entry.CheckNow()
		return js.Null()
	})
	return js.ValueOf(m)
}

type jsReferralCodeEntryListener struct{ cb js.Value }

func (self *jsReferralCodeEntryListener) ReferralCodeEntryChanged(snapshot *sdk.ReferralCodeEntrySnapshot) {
	self.cb.Invoke(jsJson(snapshot))
}
