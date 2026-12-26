package main

// Builds a page's program as a release serves it: with the overlay's sort and runtime (overlay.go), without a table of points
// (point_table.go), then packed. Everything that builds the page's program calls this, so that what is measured and tested
// is what is served.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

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
	build := overlay.command([]string{"GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0"}, "build", append([]string{"-o", unpackedPath}, withBuildTag(goArgs, pointTableTag)...)...)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("go build: %w", err)
	}
	return packFile(unpackedPath, args.outPath, args.settings)
}
