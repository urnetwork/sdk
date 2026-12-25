// Every page's controller that the sdk opens crosses the C ABI as a handle. One that
// isn't listed in behavioralTypes crosses as an empty record, and no app can call it.
package main

import (
	"go/types"
	"strings"
	"testing"
)

func TestEveryViewControllerIsAHandle(t *testing.T) {
	const suffix = "ViewController"
	g := testingPreferenceGenerator(t)
	opened := 0
	for _, name := range g.scope.Names() {
		object, ok := g.scope.Lookup(name).(*types.TypeName)
		if !ok || !behavioralTypes[name] {
			continue
		}
		methods := types.NewMethodSet(types.NewPointer(object.Type()))
		for i := range methods.Len() {
			method := methods.At(i).Obj()
			results := method.Type().(*types.Signature).Results()
			if !method.Exported() || results.Len() == 0 {
				continue
			}
			pointer, ok := results.At(0).Type().(*types.Pointer)
			if !ok {
				continue
			}
			named, ok := pointer.Elem().(*types.Named)
			if !ok || !strings.HasSuffix(named.Obj().Name(), suffix) {
				continue
			}
			if _, skipped := g.typeSkipReason(named.Obj().Name()); skipped {
				continue
			}
			opened += 1
			if g.classify(pointer).kind != kindHandle {
				t.Errorf("%s.%s gives %s as data: list it in behavioralTypes", name, method.Name(), named.Obj().Name())
			}
		}
	}
	// a generator that finds none proves nothing
	if opened < 50 {
		t.Errorf("%d methods open a view controller", opened)
	}
}
