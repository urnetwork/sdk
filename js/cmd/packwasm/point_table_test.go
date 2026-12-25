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
