package main

import (
	"go/types"
	"regexp"
	"strings"
	"testing"
)

// Every declared shape belongs to a type that still has its own MarshalJSON,
// and a keyed list crosses only as a struct's field, the one place its
// conversion is generated for.
func TestOwnJsonShapesAreCurrent(t *testing.T) {
	// before the generation, which leaves the module's directory
	g := testingPreferenceGenerator(t)
	wrapper := testingCallbackStringRead(t, testingCallbackStringGenerate(t), "include", "urnetwork_sdk.hpp")
	for name, shape := range ownJsonShapes {
		named, ok := types.Unalias(testingPreferenceType(t, g, name).Type()).(*types.Named)
		if !ok {
			t.Fatalf("%s is not a named type", name)
		}
		method := types.NewMethodSet(types.NewPointer(named)).Lookup(nil, "MarshalJSON")
		if method == nil || 1 < len(method.Index()) {
			t.Errorf("%s has no MarshalJSON of its own any more", name)
		}
		if shape.keyedBy == "" {
			continue
		}
		fieldUse := regexp.MustCompile(`^(using ` + name + ` = std::vector<\w+>;|\tstd::optional<` + name + `> \w+;|\t\t` + name + ` tmp\{\};)$`)
		for _, line := range strings.Split(wrapper, "\n") {
			if strings.Contains(line, name) && !fieldUse.MatchString(line) {
				t.Errorf("%s crosses outside a struct's field: %s", name, line)
			}
		}
	}
}
