package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// A program that defines URNETWORK_SDK_DECLARATIONS sees the header without its functions, and
// compiles them once, in the file that defines URNETWORK_SDK_BODIES. The two halves are one api:
// what the first declares, the second defines, once and for the same platforms.
func TestHeaderHalvesDeclareAndDefineTheSameFunctions(t *testing.T) {
	declarations, definitions := testingHeaderHalves(t, testingGeneratedFile(t, "..", "include", "urnetwork_sdk.hpp"))
	declared, defined := testingDeclaredFunctions(declarations), testingDefinedFunctions(definitions)
	if len(defined) < 1000 {
		t.Fatalf("found %d definitions in the header", len(defined))
	}
	for _, function := range slices.Sorted(maps.Keys(defined)) {
		if defined[function] != 1 || declared[function] != 1 {
			t.Errorf("%s is declared %d times and defined %d times", function, declared[function], defined[function])
		}
	}
	for _, function := range slices.Sorted(maps.Keys(declared)) {
		if defined[function] == 0 {
			t.Errorf("%s is declared and not defined", function)
		}
	}
}

// testingHeaderHalves separates the header into what URNETWORK_SDK_DECLARATIONS keeps and what it leaves out.
func testingHeaderHalves(t *testing.T, header string) (string, string) {
	t.Helper()
	var declarations, definitions strings.Builder
	depth := 0 // of the #if lines inside a section of definitions, that section's own included
	for _, line := range strings.SplitAfter(header, "\n") {
		switch {
		case line == "#if !defined(URNETWORK_SDK_DECLARATIONS) || defined(URNETWORK_SDK_BODIES)\n":
			if depth != 0 {
				t.Fatal("a section of definitions is inside another")
			}
			depth = 1
			continue
		case depth == 0:
			declarations.WriteString(line)
			continue
		case strings.HasPrefix(line, "#if"):
			depth += 1
		case strings.HasPrefix(line, "#endif"):
			depth -= 1
		}
		if 0 < depth {
			definitions.WriteString(line)
		}
	}
	return declarations.String(), definitions.String()
}

// testingFunctionScope follows the lines of a half: the platforms and the namespace a line is in.
type testingFunctionScope struct {
	unix   string
	detail string
}

func (s *testingFunctionScope) read(line string) {
	switch {
	case line == "#if !defined(_WIN32)":
		s.unix = "unix only: "
	case strings.HasPrefix(line, "#endif"):
		s.unix = ""
	case line == "namespace detail {":
		s.detail = "detail::"
	case line == "} // namespace detail":
		s.detail = ""
	}
}

func testingDefinedFunctions(definitions string) map[string]int {
	functions := map[string]int{}
	var scope testingFunctionScope
	for line := range strings.SplitSeq(definitions, "\n") {
		scope.read(line)
		if signature, found := strings.CutPrefix(line, hppInline); found {
			functions[scope.unix+scope.detail+strings.TrimSuffix(signature, " {")] += 1
		}
	}
	return functions
}

// A method is counted under the name its definition has: "Sub Device::addListener(...) const".
func testingDeclaredFunctions(declarations string) map[string]int {
	functions := map[string]int{}
	var scope testingFunctionScope
	class := ""
	for line := range strings.SplitSeq(declarations, "\n") {
		scope.read(line)
		signature, isDeclaration := strings.CutSuffix(line, ";")
		head, _, isFunction := strings.Cut(signature, "(")
		switch {
		case strings.HasPrefix(line, "class ") && strings.HasSuffix(line, "{"):
			class = strings.Fields(line)[1]
		case strings.HasPrefix(line, "}"):
			class = ""
		case !isDeclaration || !isFunction || strings.Contains(signature, " = ") || strings.HasPrefix(line, "using "):
			// not a function's declaration
		case class == "" && !strings.HasPrefix(line, "\t"):
			functions[scope.unix+scope.detail+signature] += 1
		case class != "" && !strings.HasPrefix(line, "\t\t"):
			name := strings.LastIndex(head, " ") + 1
			functions[scope.unix+strings.TrimPrefix(signature[:name], "\t")+class+"::"+signature[name:]] += 1
		}
	}
	return functions
}
