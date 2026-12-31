package main

// Builds a page's program as a release serves it: with the overlay's sort and runtime (overlay.go), without a table of points
// (point_table.go) and with calls instead of copies in our own packages, then packed. Everything that builds the page's program
// calls this, so that what is measured and tested is what is served.

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// The packages whose calls Go doesn't inline in any program of a page: the sdk's, whose calls are a screen's.
var uninlinedPackages = []string{
	"github.com/urnetwork/sdk",
	"github.com/urnetwork/sdk/js/cmd/sidecarwasm",
}

// The main package of the page Worker's programs, sidecar.wasm and sidecar-whole.wasm.
const workerMain = "sidecarwasm"

// Those of the Worker's programs besides: the rest of ours but connect, and the shell's two parsers. Inlined, their code is
// some 13 MB larger, which takes the program past what the owner allows it (owner decision 1492). A session's stream and its
// rendering take up to a tenth longer without, and a search and an access check some microseconds more. connect, whose loops
// carry packets, and the packages of others keep theirs, and so do the smaller programs, which grow by up to a tenth without:
// Go finds less there that nothing calls.
var workerUninlinedPackages = []string{
	"github.com/urnetwork/sdk/js/pageworker",
	"github.com/urnetwork/sdk/js/sidecarworker",
	"github.com/urnetwork/sidecar/...",
	"github.com/itchyny/gojq/...",
	"mvdan.cc/sh/v3/...",
}

// go build's flags for them, for the main package that goArgs end with. They stand before the caller's own, and Go takes the
// last that names a package.
func uninlinedFlags(goArgs []string) []string {
	packages := uninlinedPackages
	if len(goArgs) != 0 && path.Base(goArgs[len(goArgs)-1]) == workerMain {
		packages = slices.Concat(packages, workerUninlinedPackages)
	}
	flags := []string{}
	for _, name := range packages {
		flags = append(flags, "-gcflags="+name+"=-l")
	}
	return flags
}

type buildArgs struct {
	// the packed program
	outPath string
	// the program that it is packed from, which finds the names and lines of its errors. Empty keeps none
	unpackedPath string
	// an overlay of the caller's, empty for none
	overlayPath string
	// which init functions stay (inits.go), nil for all
	inits    *keptInits
	settings *packSettings
	// what go build takes besides the output and the overlay: its flags and the package
	goArgs []string
}

// Builds, packs and prints the report. A build that fails leaves neither file, nor an earlier one.
func buildPage(args *buildArgs) (returnErr error) {
	for _, path := range []string{args.outPath, args.unpackedPath} {
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		defer func() {
			if returnErr != nil {
				os.Remove(path)
			}
		}()
	}
	directory, err := os.MkdirTemp("", "packwasm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	unpackedPath := args.unpackedPath
	if unpackedPath == "" {
		unpackedPath = filepath.Join(directory, "unpacked.wasm")
	}
	if unpackedPath, err = filepath.Abs(unpackedPath); err != nil {
		return err
	}
	overlayPath, goArgs := args.overlayPath, args.goArgs
	if args.inits != nil {
		if overlayPath, goArgs, err = args.inits.overlay(directory, overlayPath, goArgs); err != nil {
			return err
		}
	}
	overlay, err := newGoOverlay(directory, overlayPath)
	if err != nil {
		return err
	}
	goArgs = slices.Concat([]string{"-o", unpackedPath}, uninlinedFlags(goArgs), withBuildTag(goArgs, pointTableTag))
	build := overlay.command([]string{"GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0"}, "build", goArgs...)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("go build: %w", err)
	}
	return packFile(unpackedPath, args.outPath, args.settings)
}
