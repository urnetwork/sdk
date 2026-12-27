package main

import (
	"slices"
	"testing"
)

// A struct is defined after what it holds and after the elements of its lists. A list whose element
// leads back to the struct can't have that, and is no error.
func TestStructsAreDefinedAfterTheTypesTheyName(t *testing.T) {
	listElems := map[string]string{"KeyList": "Key", "NodeList": "Node", "NameList": "std::string"}
	for _, test := range []struct {
		name  string
		types map[string][]string // the fields' c++ types
		order []string
	}{
		{"a list", map[string][]string{"Answer": {"int64_t", "std::vector<Key>"}, "Key": {"std::string"}}, []string{"Key", "Answer"}},
		{"a named list", map[string][]string{"Answer": {"KeyList", "NameList"}, "Key": nil}, []string{"Key", "Answer"}},
		{"a list in a map", map[string][]string{"Answer": {"std::map<std::string, std::vector<Key>>"}, "Key": nil}, []string{"Key", "Answer"}},
		{"held directly and in a map", map[string][]string{"A": {"C"}, "B": {"std::map<std::string, D>"}, "C": nil, "D": nil}, []string{"C", "A", "D", "B"}},
		{"a longer name", map[string][]string{"Answer": {"std::vector<Answers>"}, "Answers": nil}, []string{"Answers", "Answer"}},
		{"a list of itself", map[string][]string{"Leaf": nil, "Node": {"NodeList", "Leaf"}}, []string{"Leaf", "Node"}},
		{"lists of each other", map[string][]string{"A": {"std::vector<B>"}, "B": {"std::vector<A>"}}, []string{"A", "B"}},
		{"a list of what holds it", map[string][]string{"A": {"std::vector<B>"}, "B": {"A"}}, []string{"A", "B"}},
		{"a list that leads back through a third", map[string][]string{"A": {"std::vector<B>"}, "B": {"C"}, "C": {"std::vector<A>", "Key"}, "Key": nil},
			[]string{"A", "Key", "C", "B"}},
	} {
		models := map[string][]hppField{}
		for name, cppTypes := range test.types {
			models[name] = nil
			for _, cppType := range cppTypes {
				models[name] = append(models[name], hppField{cppType: cppType})
			}
		}
		if order, err := hppTypeOrder(models, listElems); err != nil || !slices.Equal(order, test.order) {
			t.Errorf("%s: defined in the order %v (%v), not %v", test.name, order, err, test.order)
		}
	}

	held := map[string][]hppField{"A": {{cppType: "B"}}, "B": {{cppType: "A"}}}
	if _, err := hppTypeOrder(held, nil); err == nil {
		t.Error("two structs that hold each other have no order, and no error says so")
	}
}
