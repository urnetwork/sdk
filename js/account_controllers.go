//go:build js

package main

import (
	"syscall/js"

	"github.com/urnetwork/sdk"
)

// The sidecar's screens that need no sidecar in this browser: their controllers
// read through the Api alone, so they run here, under the ur.io sign-in, and
// not in the page's Worker. account_views.json names them, and gen_views.go
// writes account_controllers_table_js.go from it.
//
// The page opens, acts and reads by the names the Worker's views have
// (cmd/sidecarwasm/page_controllers_js.go), with the same named arguments, so a
// screen does not know which of the two it draws.

// How a value crosses.
type accountControllerArgKind int

const (
	accountControllerArgText accountControllerArgKind = iota
	accountControllerArgBool
	accountControllerArgInteger
	accountControllerArgNumber
)

type accountControllerParam struct {
	name string
	kind accountControllerArgKind
}

type accountControllerParams []accountControllerParam

// What an action takes, by the actions' names.
type accountControllerActions []struct {
	name   string
	params accountControllerParams
}

func (self accountControllerActions) params(name string) (accountControllerParams, bool) {
	for _, action := range self {
		if action.name == name {
			return action.params, true
		}
	}
	return nil, false
}

// Whether args is an object of exactly these params, each of its kind.
// Undefined is one of none.
func (self accountControllerParams) match(args js.Value) bool {
	if args.Type() != js.TypeObject {
		return len(self) == 0 && args.IsUndefined()
	}
	if js.Global().Get("Object").Call("keys", args).Length() != len(self) {
		return false
	}
	for _, param := range self {
		value := args.Get(param.name)
		switch param.kind {
		case accountControllerArgText:
			if value.Type() != js.TypeString {
				return false
			}
		case accountControllerArgBool:
			if value.Type() != js.TypeBoolean {
				return false
			}
		case accountControllerArgInteger:
			if !js.Global().Get("Number").Call("isSafeInteger", value).Bool() {
				return false
			}
		case accountControllerArgNumber:
			if !js.Global().Get("Number").Call("isFinite", value).Bool() {
				return false
			}
		}
	}
	return true
}

// Values the params matched, by name.
type accountControllerArgs struct {
	values js.Value
}

// The table reads each value through these, so none of the four is inlined there.
//
//go:noinline
func (self accountControllerArgs) text(name string) string {
	return self.values.Get(name).String()
}

//go:noinline
func (self accountControllerArgs) bool(name string) bool {
	return self.values.Get(name).Bool()
}

//go:noinline
func (self accountControllerArgs) integer(name string) int64 {
	return int64(self.values.Get(name).Float())
}

//go:noinline
func (self accountControllerArgs) number(name string) float64 {
	return self.values.Get(name).Float()
}

// One controller of the generated table.
type accountControllerOpener struct {
	name    string
	params  accountControllerParams
	actions accountControllerActions
	open    func(owner *sdk.Api, args accountControllerArgs) *accountControllerCalls
}

// The generated table by the controllers' names.
var accountControllerOpeners = accountControllersByName(accountControllerTable)

func accountControllersByName(table []accountControllerOpener) map[string]*accountControllerOpener {
	openers := map[string]*accountControllerOpener{}
	for i := range table {
		openers[table[i].name] = &table[i]
	}
	return openers
}

// An open controller's calls, each typed in the table. act takes only an action
// and args that its opener's actions matched.
type accountControllerCalls struct {
	lifecycle sdk.ViewController
	listen    func(changed func()) sdk.Sub
	since     func(version int64) (snapshot any, nowVersion int64)
	act       func(action string, args accountControllerArgs) (any, error)
}

func (self *accountControllerCalls) Start() {
	self.lifecycle.Start()
}

func (self *accountControllerCalls) Stop() {
	self.lifecycle.Stop()
}

func (self *accountControllerCalls) Close() {
	self.lifecycle.Close()
}

func (self *accountControllerCalls) GetSnapshot() any {
	return self.GetSnapshotSince(0)
}

func (self *accountControllerCalls) GetSnapshotSince(version int64) any {
	snapshot, _ := self.since(version)
	if snapshot == nil {
		// nothing changed since version
		snapshot, _ = self.since(0)
	}
	return snapshot
}

// The controller of name over api: what jsSidecarViewController gives, and
//
//	vc.act(action, args)   // {ok, code, value?}: "invalid" for an action or
//	                       // arguments it does not have, "failed" for a refusal
//
// null when there is no such controller, or it opens with other arguments. The
// page starts it.
func openAccountController(api *sdk.Api, openers map[string]*accountControllerOpener, name string, args js.Value) js.Value {
	opener, ok := openers[name]
	if !ok || !opener.params.match(args) {
		return js.Null()
	}
	calls := opener.open(api, accountControllerArgs{values: args})
	if calls == nil {
		return js.Null()
	}
	bound := jsSidecarViewController(calls, calls.listen, nil)
	bound.Set("act", js.FuncOf(func(this js.Value, args []js.Value) any {
		action := stringArg(args, 0)
		values := js.Undefined()
		if 1 < len(args) {
			values = args[1]
		}
		params, ok := opener.actions.params(action)
		if !ok || !params.match(values) {
			return map[string]any{"ok": false, "code": "invalid"}
		}
		value, err := calls.act(action, accountControllerArgs{values: values})
		if err != nil {
			return map[string]any{"ok": false, "code": "failed"}
		}
		answer := map[string]any{"ok": true, "code": ""}
		if value != nil {
			answer["value"] = value
		}
		return answer
	}))
	return bound
}
