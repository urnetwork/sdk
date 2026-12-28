package main

import (
	"regexp"
	"strings"
	"testing"
)

// A free function that takes a callback, a process-wide setter such as
// SetCountryNamer, hands it to the library for the rest of the process. The
// wrapper kept such a callback with `retain(...)`, a member of the handle
// classes, which a free function does not have, so the header did not compile
// for the first free function that took one.

// The free function keeps its callback for the process; no free function calls
// a member's retain.
func TestFreeFunctionCallbackIsRetainedForTheProcess(t *testing.T) {
	outputDirectory := testingCallbackStringGenerate(t)
	wrapper := testingCallbackStringRead(t, outputDirectory, "include", "urnetwork_sdk.hpp")

	setter := regexp.MustCompile(`(?s)\nURNETWORK_SDK_INLINE void setCountryNamer\(CountryNamer namer\) \{.*?\n\}\n`).FindString(wrapper)
	if setter == "" {
		t.Fatal("urnetwork_sdk.hpp has no free setCountryNamer(CountryNamer)")
	}
	if !strings.Contains(setter, "\t\tdetail::retainForProcess(namer_fn);\n") {
		t.Errorf("setCountryNamer does not keep its callback for the process:\n%s", setter)
	}
	if !strings.Contains(wrapper, "\ninline void retainForProcess(std::shared_ptr<void> p) {\n") {
		t.Error("urnetwork_sdk.hpp has no detail::retainForProcess")
	}

	// each function's definition is inline or, in a program that compiles them once, not (URNETWORK_SDK_INLINE)
	definitions := regexp.MustCompile(`(?s)\n(?:URNETWORK_SDK_INLINE|inline) [^\n]*?\) (?:const )?\{\n.*?\n\}`).FindAllString(wrapper, -1)
	if len(definitions) == 0 {
		t.Fatal("no inline definition was found")
	}
	memberRetain := regexp.MustCompile(`\n\t+retain\(`)
	freeFunctionCount := 0
	for _, definition := range definitions {
		header, _, _ := strings.Cut(strings.TrimPrefix(definition, "\n"), "\n")
		name, _, _ := strings.Cut(header, "(")
		if strings.Contains(name[strings.LastIndex(name, " ")+1:], "::") {
			// a member: its receiver keeps the callback
			continue
		}
		freeFunctionCount += 1
		if memberRetain.MatchString(definition) {
			t.Errorf("a free function calls a member's retain:\n%s", definition)
		}
	}
	if freeFunctionCount == 0 {
		t.Fatal("no free function was found")
	}
}
