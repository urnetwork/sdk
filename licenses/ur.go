// ur's own list, for `ur licenses`: every module that a copy of ur links, and what it carries of others beside them. The
// apps show theirs under Settings, and a program for the terminal has to bring its texts too. sidecar can't import the
// sdk, so the list is a file there, sidecar/cli/licenses.json.gz: the runtime form of license.yml, compressed, with ur
// itself first.
//
//	go run ./licenses -ur          writes it
//	go run ./licenses -check ur    collects it again and fails where the file says anything else
//
// Both work offline: every text is a file of the module cache, of a sibling checkout or of this folder.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	urApp = "ur"
	// from the folder that holds the checkouts
	urListPath = "sidecar/cli/licenses.json.gz"
	// extra.yml's entry for the tables that sidecarUnicodeAsset holds
	urUnicodeName = "regex-syntax and Unicode data"
	// Windows' is a program of its own below it, as the Makefile's tun-helper says
	urTunHelper = "./ur-tun-helper"
)

var urApps = []string{urApp}

// The programs of ur's download, by the variable of sidecar/cli/Makefile that names their systems.
var urPrograms = map[string]struct{ tags, folder string }{
	"TARGETS":            {"", "./ur"},
	"ENGINE_TARGETS":     {"ur_engine", "./ur-engine"},
	"TUN_HELPER_TARGETS": {"", urTunHelper},
}

// What a release builds, as its Makefile says, and the ur that is in the image of an enclave. The compiler of Go apps
// comes into a release's ur with an overlay that isn't there yet: it is Go's own, and extra.yml has the rest of it.
func urGoTargets(cliDir string) ([]goTarget, error) {
	makefile, err := os.ReadFile(filepath.Join(cliDir, "Makefile"))
	if err != nil {
		return nil, err
	}
	target := func(system string, tags string, folder string) (goTarget, error) {
		goos, goarch, ok := strings.Cut(system, "/")
		if !ok {
			return goTarget{}, fmt.Errorf("%s names the system %q", filepath.Join(cliDir, "Makefile"), system)
		}
		if goos == "windows" && folder == urTunHelper {
			folder += "/windows"
		}
		return goTarget{cliDir, []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}, tags, []string{folder}, urApps}, nil
	}
	enclave, err := target("linux/amd64", "ur_enclave", "./ur")
	if err != nil {
		return nil, err
	}
	targets := []goTarget{enclave}
	for _, variable := range slices.Sorted(maps.Keys(urPrograms)) {
		program := urPrograms[variable]
		match := regexp.MustCompile(`(?m)^` + variable + ` \?= (\S.*)$`).FindSubmatch(makefile)
		if match == nil {
			return nil, fmt.Errorf("%s has no %s", filepath.Join(cliDir, "Makefile"), variable)
		}
		for _, system := range strings.Fields(string(match[1])) {
			one, err := target(system, program.tags, program.folder)
			if err != nil {
				return nil, err
			}
			targets = append(targets, one)
		}
	}
	return targets, nil
}

func collectUr() (*licenseFile, error) {
	targets, err := urGoTargets(filepath.Join(rootDir, filepath.FromSlash(filepath.Dir(urListPath))))
	if err != nil {
		return nil, err
	}
	entries, err := collectGoTargets(targets, true)
	if err != nil {
		return nil, err
	}
	extras, err := collectExtraFor(urApps)
	if err != nil {
		return nil, err
	}
	list := &licenseFile{Entries: append(entries, extras...)}
	if err := checkPolicy(list.Entries, func(e *entry) string { return e.text }); err != nil {
		return nil, err
	}
	list.finish()
	at := slices.IndexFunc(list.Entries, func(e *entry) bool { return e.Name == sidecarModuleName })
	if at < 0 {
		return nil, errors.New("ur links no " + sidecarModuleName)
	}
	// ur itself, whose version is the one that runs. The parts of others that its NOTICE names have entries of their own.
	ur := list.Entries[at]
	ur.Name, ur.Spdx, ur.Copyright = urApp, "MPL-2.0", strings.SplitN(ur.Copyright, "\n", 2)[0]
	list.Entries = append([]*entry{ur}, slices.Delete(list.Entries, at, at+1)...)
	return list, nil
}

func writeUr() error {
	if err := readInputs(); err != nil {
		return err
	}
	list, err := collectUr()
	if err != nil {
		return err
	}
	data, err := list.runtimeBytes()
	if err != nil {
		return err
	}
	compressed, err := compressRuntimeBytes(data)
	if err != nil {
		return err
	}
	path := filepath.Join(rootDir, filepath.FromSlash(urListPath))
	if err := os.WriteFile(path, compressed, 0644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "licenses: wrote %s: %d entries, %d texts, %d bytes, %d compressed\n", path, len(list.Entries), len(list.Texts), len(data), len(compressed))
	return nil
}

func checkUr() error {
	list, err := collectUr()
	if err != nil {
		return err
	}
	want, err := list.runtimeBytes()
	if err != nil {
		return err
	}
	have, err := readUrList(filepath.Join(rootDir, filepath.FromSlash(urListPath)))
	if err == nil && bytes.Equal(have, want) {
		return nil
	}
	problems := []string{}
	if err != nil {
		problems = append(problems, err.Error())
	} else {
		problems = urListProblems(have, list)
	}
	return fmt.Errorf("%s is out of date (run `go run ./licenses -ur` in the sdk repo and commit the file in sidecar):\n  %s", urListPath, strings.Join(problems, "\n  "))
}

func readUrList(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return data, nil
}

// Which entries of the file differ from those of list.
func urListProblems(data []byte, list *licenseFile) []string {
	have := &licenseFile{}
	if err := json.Unmarshal(data, have); err != nil {
		return []string{err.Error()}
	}
	haveEntries := map[string]*entry{}
	for _, e := range have.Entries {
		haveEntries[e.key()] = e
	}
	problems := []string{}
	for _, e := range list.Entries {
		label := strings.TrimSpace(e.Name + " " + e.Version)
		h := haveEntries[e.key()]
		delete(haveEntries, e.key())
		switch {
		case h == nil:
			problems = append(problems, "missing "+label)
		case h.Text != e.Text || have.storedText(h) != list.storedText(e):
			problems = append(problems, label+": its text changed")
		case h.Kind != e.Kind || h.Url != e.Url || h.Spdx != e.Spdx || h.Copyright != e.Copyright || h.Notice != e.Notice || !slices.Equal(h.Apps, e.Apps):
			problems = append(problems, label+": changed")
		}
	}
	for _, h := range haveEntries {
		problems = append(problems, "stale "+strings.TrimSpace(h.Name+" "+h.Version))
	}
	if len(problems) == 0 {
		problems = append(problems, "its order or form changed")
	}
	slices.Sort(problems)
	return problems
}

// The one entry beside the Sidecar's own that may carry Unicode's terms in ur's list.
func isUrUnicode(e *entry) bool {
	return e.Name == urUnicodeName && e.Origin == "extra" && slices.Equal(e.Apps, urApps)
}

// Its text has the notices of both sources of the tables whole, and its expression names them.
func checkUrUnicode(e *entry, other string, unicode map[string][]string) error {
	terms, err := exactUnicodeTerms(unicode)
	if err != nil {
		return err
	}
	if detectOtherSpdx(other) != "MIT" || e.Spdx != "MIT AND "+strings.Join(terms, " AND ") {
		return errors.New("its notices and its SPDX expression have to name MIT and both of Unicode's licenses")
	}
	return nil
}
