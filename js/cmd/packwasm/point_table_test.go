package main

import (
	"bytes"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
)

// A page's program multiplies as every other does, and is smaller by the table.
func TestPackedProgramMultipliesWithoutTheTable(t *testing.T) {
	directory := t.TempDir()
	args := &buildArgs{
		outPath:      filepath.Join(directory, "points.wasm"),
		unpackedPath: filepath.Join(directory, "points.unpacked.wasm"),
		settings:     defaultPackSettings(),
		goArgs:       []string{"-trimpath", "-ldflags=-s -w", "./testdata/points"},
	}
	if err := buildPage(args); err != nil {
		t.Fatal(err)
	}
	packed, err := os.ReadFile(args.outPath)
	if err != nil {
		t.Fatal(err)
	}
	unpacked, err := os.ReadFile(args.unpackedPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(unpacked, []byte(pointTableStart)) || bytes.Contains(packed, []byte(pointTableStart)) {
		t.Error("the table isn't in the program, or was left in the packed one: read secp256k1's compressedbytepoints.go again")
	}
	if len(unpacked)-len(packed) < pointTableByteCount {
		t.Errorf("the packed program has %d of %d bytes", len(packed), len(unpacked))
	}
	key := secp256k1.PrivKeyFromBytes([]byte("a key of the test's own, no secret"[:32]))
	wanted := hex.EncodeToString(key.PubKey().SerializeCompressed())
	if printed := runTestProgram(t, packed, "", 0); strings.TrimSpace(printed) != wanted {
		t.Errorf("the packed program printed %q, not %s", printed, wanted)
	}
}

// A program that reads the table keeps it, and so does one with another text.
func TestPackKeepsATableThatIsRead(t *testing.T) {
	text := make([]byte, 100+pointTableByteCount)
	copy(text[50:], pointTableStart)
	for _, memory := range [][]byte{text, append(slices.Clone(text), "\x00"+pointTableReader+"\x00"...), text[:len(text)-51]} {
		before := slices.Clone(memory)
		if dropPointTable(memory); !bytes.Equal(memory, before) {
			t.Error("a text that isn't the unread table was left out")
		}
	}
}

func TestWithBuildTag(t *testing.T) {
	for _, args := range [][2]string{
		{"-trimpath .", "-tags=small -trimpath ."},
		{"-tags a,b -trimpath .", "-tags a,b,small -trimpath ."},
		{"-trimpath -tags=a .", "-trimpath -tags=a,small ."},
	} {
		if got := strings.Join(withBuildTag(strings.Fields(args[0]), "small"), " "); got != args[1] {
			t.Errorf("%s became %s", args[0], got)
		}
	}
}

// Go inlines nothing in the packages that are named, which are the sdk's, and in the Worker's programs, which have each of
// them, the rest of ours but connect and the shell's too. It goes on inlining in every other.
func TestBuildInlinesNothingInOurOwnPackages(t *testing.T) {
	worker := []string{"-trimpath", "./cmd/sidecarwasm"}
	list := exec.Command(goCommand(), slices.Concat([]string{"list", "-deps", "-tags=sidecar_page"}, uninlinedFlags(worker),
		[]string{"-f", "{{.ImportPath}} {{.Module}}", "./cmd/sidecarwasm"})...)
	list.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	list.Dir = filepath.Join("..", "..")
	list.Stderr = os.Stderr
	output, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}
	named := slices.Concat(uninlinedPackages, workerUninlinedPackages)
	if flags := uninlinedFlags(worker); len(flags) != len(named) {
		t.Errorf("a Worker's program is built with %q", flags)
	}
	if flags := uninlinedFlags([]string{"-trimpath", "./cmd/sidecartuningwasm"}); len(flags) != len(uninlinedPackages) {
		t.Errorf("a smaller program is built with %q", flags)
	}
	for _, pattern := range named {
		path, withThoseBelow := strings.CutSuffix(pattern, "/...")
		if !strings.Contains("\n"+string(output), "\n"+path+" ") && !(withThoseBelow && strings.Contains("\n"+string(output), "\n"+path+"/")) {
			t.Errorf("the page's program has no package %s", pattern)
		}
	}

	directory := t.TempDir()
	for path, content := range map[string]string{
		"sdk/go.mod":   "module github.com/urnetwork/sdk\n\ngo 1.27\n",
		"sdk/sdk.go":   "package sdk\n\nfunc Add(a int, b int) int { return a + b }\n\nfunc Three(a int) int { return Add(a, 3) }\n",
		"page/go.mod":  "module page\n\ngo 1.27\n\nrequire github.com/urnetwork/sdk v0.0.0\n\nreplace github.com/urnetwork/sdk => ../sdk\n",
		"page/main.go": "package main\n\nimport \"github.com/urnetwork/sdk\"\n\nfunc add(a int, b int) int { return a + b }\n\nfunc main() { println(add(1, 2), sdk.Three(4)) }\n",
	} {
		path = filepath.Join(directory, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// what the compiler says of its decisions in main
	decisions := func(flags []string) string {
		build := exec.Command(goCommand(), slices.Concat([]string{"build", "-gcflags=-m"}, flags, []string{"-o", os.DevNull, "."})...)
		build.Dir = filepath.Join(directory, "page")
		build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
		output, err := build.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		return string(output)
	}
	const own, other = "inlining call to add", "inlining call to sdk.Three"
	if text := decisions(nil); !strings.Contains(text, own) || !strings.Contains(text, other) {
		t.Fatalf("Go inlines too little here for a test:\n%s", text)
	}
	if text := decisions(uninlinedFlags(nil)); !strings.Contains(text, own) || strings.Contains(text, other) {
		t.Errorf("the compiler inlined otherwise:\n%s", text)
	}
}

// The tag means secp256k1's table and nothing else in what a page loads.
func TestPointTableTagChangesNoOtherPackage(t *testing.T) {
	files := func(tags string, main string) []string {
		list := exec.Command(goCommand(), "list", "-deps", "-tags="+tags, "-f", `{{$path := .ImportPath}}{{range .GoFiles}}{{$path}}/{{.}} {{end}}`, main)
		list.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
		list.Dir = filepath.Join("..", "..")
		list.Stderr = os.Stderr
		output, err := list.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(output))
	}
	const directory = "github.com/decred/dcrd/dcrec/secp256k1/v4/"
	for _, tags := range []string{"sidecar_page", "sidecar_http"} {
		with, without := files(tags+","+pointTableTag, "./cmd/sidecarwasm"), files(tags, "./cmd/sidecarwasm")
		for _, file := range with {
			if !slices.Contains(without, file) && file != directory+"curve_embedded.go" {
				t.Errorf("%s: the tag brings %s in", tags, file)
			}
		}
		for _, file := range without {
			if !slices.Contains(with, file) && file != directory+"curve_precompute.go" {
				t.Errorf("%s: the tag leaves %s out", tags, file)
			}
		}
	}
}
