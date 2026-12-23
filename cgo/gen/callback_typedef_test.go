package main

import (
	"go/token"
	"go/types"
	"testing"
)

func testingCallbackInterface(pkg *types.Package, name string) *types.Named {
	changed := types.NewFunc(token.NoPos, pkg, "Changed", types.NewSignatureType(nil, nil, nil, nil, nil, false))
	iface := types.NewInterfaceType([]*types.Func{changed}, nil).Complete()
	return types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), iface, nil)
}

// Two callbacks of one name in C stop the generator, and a second run in the
// same process does not.
func TestCallbacksOfOneNameStopTheGenerator(t *testing.T) {
	previousCallbacks := callbackCache
	t.Cleanup(func() {
		callbackCache = previousCallbacks
	})
	pkg := types.NewPackage("example.com/sdk", "sdk")
	var g *gen
	for range 2 {
		callbackCache = map[string]*callbackInfo{}
		g = &gen{pkg: pkg, scope: pkg.Scope(), callbacks: map[string]*types.Named{}, callbackTypedefs: map[string]string{}}
		if _, err := g.callback(testingCallbackInterface(pkg, "RecordsListener")); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("RecordsListener and RecordsCallback were both given one name")
		}
	}()
	g.callback(testingCallbackInterface(pkg, "RecordsCallback"))
}
