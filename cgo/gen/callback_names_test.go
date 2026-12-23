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
