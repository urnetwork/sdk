package main

import (
	"os"
	"regexp"
	"testing"
)

// Every c function pointer type is declared once: a listener and a callback of the same
// name used to get one c name with two signatures, which no c compiler takes.
func TestCallbackTypesAreDeclaredOnce(t *testing.T) {
	for _, path := range []string{"../callbacks.h", "../include/urnetwork_sdk.h"} {
		header, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		declared := map[string]bool{}
		for _, match := range regexp.MustCompile(`(?m)^typedef [^;]*\(\*(urnet_\w+)\)\(`).FindAllStringSubmatch(string(header), -1) {
			if declared[match[1]] {
				t.Errorf("%s declares %s twice", path, match[1])
			}
			declared[match[1]] = true
		}
		if len(declared) == 0 {
			t.Fatalf("%s declares no callback types", path)
		}
	}
}

// A method's body names its own object by handle(), so no parameter may be called that: the
// header's bodies are compiled once for each sdk, and an app's whole build ended there.
func TestNoParameterHidesTheObjectsHandle(t *testing.T) {
	header, err := os.ReadFile("../include/urnetwork_sdk.hpp")
	if err != nil {
		t.Fatal(err)
	}
	heads := regexp.MustCompile(`(?m)^URNETWORK_SDK_INLINE [^\n]*\w+::\w+\([^\n]*\{$`).FindAllString(string(header), -1)
	if len(heads) < 1000 {
		t.Fatalf("only %d methods found in the header", len(heads))
	}
	hides := regexp.MustCompile(`[ *&]handle[,)]`)
	for _, head := range heads {
		if hides.MatchString(head) {
			t.Error(head)
		}
	}
}
