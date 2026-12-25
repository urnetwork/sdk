// Command linkcheck fails when a Go library or program under the given
// directories links one module under two paths: with and without a major
// version (/vN), or under two major versions. A release build moves every
// urnetwork module to a major version path (/vNNNN) and rewrites its Go
// sources' imports; an import it missed is resolved from the module proxy next
// to the rewritten one, and the two copies' package inits collide as the
// library loads. 2026.12.5 and 2026.12.6 linked two glogs into the android
// library (the binding's callback log, sdk/build/cmd/gobind), and every launch
// panicked with "flag redefined: log_dir".
//
// It also fails when one links a wasm runtime (wazero). This builds the phones'
// libraries, and wazero makes no machine code on iOS or Android: it falls back
// to its interpreter without saying so, which took 36 s for work a web engine
// did in 0.6 s. Go apps run in the phone's web engine (sidecar
// DESIGN-COMPUTE.md section 58, CO-194).
//
// It reads each Go binary's build info (go version -m); a file without one is
// not a Go binary and is skipped. Every directory must hold at least one Go
// binary, so a check of the wrong place fails rather than passes.
//
// Usage: linkcheck DIR...
package main

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: linkcheck DIR...")
		os.Exit(2)
	}
	if err := checkDirs(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "linkcheck: %v\n", err)
		os.Exit(1)
	}
}

// Checks every Go binary under dirs.
func checkDirs(dirs []string) error {
	problems := []string{}
	for _, dir := range dirs {
		count := 0
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			info, err := buildinfo.ReadFile(path)
			if err != nil {
				// not a Go binary
				return nil
			}
			count += 1
			paths := modulePaths(info)
			for _, problem := range append(modulesUnderTwoPaths(paths), wasmRuntimes(paths)...) {
				problems = append(problems, fmt.Sprintf("%s: %s", path, problem))
			}
			return nil
		})
		if err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("%s: no Go binary to check", dir)
		}
	}
	if 0 < len(problems) {
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

// The paths of the modules a binary links: its own and its dependencies, each
// as it was required (a replacement keeps the required path).
func modulePaths(info *buildinfo.BuildInfo) []string {
	paths := []string{}
	if info.Main.Path != "" {
		paths = append(paths, info.Main.Path)
	}
	for _, dep := range info.Deps {
		paths = append(paths, dep.Path)
	}
	return paths
}

// The module of the wasm runtime that desktops run Go apps with.
const wazeroModulePath = "github.com/tetratelabs/wazero"

// One line for each wasm runtime among the modules.
func wasmRuntimes(paths []string) []string {
	problems := []string{}
	for _, path := range paths {
		if pathWithoutMajorVersion(path) == wazeroModulePath {
			problems = append(problems, fmt.Sprintf("%s is linked: it only interprets on a phone, where Go apps run in the web engine", path))
		}
	}
	return problems
}

// One line for each module linked under more than one path.
func modulesUnderTwoPaths(paths []string) []string {
	byModule := map[string]map[string]bool{}
	for _, path := range paths {
		module := pathWithoutMajorVersion(path)
		if byModule[module] == nil {
			byModule[module] = map[string]bool{}
		}
		byModule[module][path] = true
	}
	problems := []string{}
	for module, modulePaths := range byModule {
		if len(modulePaths) < 2 {
			continue
		}
		linked := []string{}
		for path := range modulePaths {
			linked = append(linked, path)
		}
		sort.Strings(linked)
		problems = append(problems, fmt.Sprintf("%s is linked under %d paths (%s): their package inits run twice", module, len(linked), strings.Join(linked, ", ")))
	}
	sort.Strings(problems)
	return problems
}

// path without a trailing major version element (/v2 and up).
func pathWithoutMajorVersion(path string) string {
	i := strings.LastIndex(path, "/v")
	if i < 0 {
		return path
	}
	digits := path[i+len("/v"):]
	if digits == "" || digits == "0" || digits == "1" || digits[0] == '0' {
		return path
	}
	for _, digit := range digits {
		if digit < '0' || '9' < digit {
			return path
		}
	}
	return path[:i]
}
