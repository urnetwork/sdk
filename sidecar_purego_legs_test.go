//go:build !ios_extension && !ios && !android && !js

package sdk

// The phones' builds link purego, by which the core opens the local engine's library (../sidecar's
// infer_engine_litert.go), and purego needs cgo there. The tests that compile those builds with no cgo, NDK or Xcode
// take it with its one cgo file's functions in Go, which are only compiled: every other line of it stays.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const testingPuregoModule = "github.com/ebitengine/purego"

// What dlfcn_android.go calls of internal/cgo, in the place of its cgo file.
const testingPuregoDlfcnSource = `package cgo

func Dlopen(filename string, flag int) (uintptr, error) { panic("compiled alone") }

func Dlsym(handle uintptr, symbol string) (uintptr, error) { panic("compiled alone") }

func Dlclose(handle uintptr) error { panic("compiled alone") }
`

// The arguments with which a go command in this module takes that purego: the module file, beside its sums, that names
// a copy of it.
func testingPuregoWithoutCgo(t *testing.T) []string {
	t.Helper()
	command := exec.Command("go", "mod", "download", "-json", testingPuregoModule)
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly")
	output, err := command.Output()
	module := struct{ Dir string }{}
	if err != nil || json.Unmarshal(output, &module) != nil || module.Dir == "" {
		t.Fatalf("finding %s: %v\n%s", testingPuregoModule, err, output)
	}
	directory := t.TempDir()
	puregoDirectory := filepath.Join(directory, "purego")
	if err := os.CopyFS(puregoDirectory, os.DirFS(module.Dir)); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		filepath.Join(puregoDirectory, "is_ios.go"):                                []byte("package purego\n"),
		filepath.Join(puregoDirectory, "internal", "cgo", "dlfcn_android_none.go"): []byte(testingPuregoDlfcnSource),
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "go.mod" {
			data = append(data, []byte("\nreplace "+testingPuregoModule+" => "+puregoDirectory+"\n")...)
		}
		files[filepath.Join(directory, name)] = data
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return []string{"-modfile=" + filepath.Join(directory, "go.mod")}
}
