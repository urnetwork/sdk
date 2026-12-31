package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ur's list has what each of its programs links on each of its systems, the license files below a module's top and the
// parts that extra.yml names for ur, with ur itself first. The check fails for each way in which the file can be behind.
func TestUrListIsWhatUrLinks(t *testing.T) {
	oldSdk, oldRepo, oldRoot, oldExtra, oldOffline := sdkDir, sdkRepoDir, rootDir, extra, offline
	t.Cleanup(func() { sdkDir, sdkRepoDir, rootDir, extra, offline = oldSdk, oldRepo, oldRoot, oldExtra, oldOffline })
	for name, value := range map[string]string{"GOFLAGS": "", "GOENV": "off", "GOWORK": "off", "GOPROXY": "off", "GOSUMDB": "off"} {
		t.Setenv(name, value)
	}
	root := t.TempDir()
	write := func(path string, contents string) {
		t.Helper()
		path = filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const mit = "MIT License\n\nCopyright (c) 2026 Fixture\n\nPermission is hereby granted, free of charge.\n"
	write("sdk/go.mod", "module github.com/urnetwork/sdk\n\ngo 1.26\n")
	extraYml := `entries:
  - {name: tables, version: "1", kind: data, origin: vendored, apps: [ur], spdx: MIT, sidecar_files: [third_party/tables/LICENSE]}
  - {name: both, kind: software, origin: vendored, apps: [linux, ur], spdx: MIT, text: Permission is hereby granted.}
  - {name: apps alone, kind: software, origin: vendored, apps: [all], spdx: MIT, text: Permission is hereby granted.}
`
	write("sdk/licenses/extra.yml", extraYml)
	modules := []string{"everywhere", "windows", "engine", "helper", "service", "enclave", "unused"}
	goMod := "module github.com/urnetwork/sidecar/cli\n\ngo 1.26\n\nrequire (\n\tgithub.com/urnetwork/sidecar v0.0.0\n"
	replaces := "\nreplace github.com/urnetwork/sidecar => ..\n"
	for _, name := range modules {
		goMod += "\tfixture.example/" + name + " v1.2.3\n"
		replaces += "replace fixture.example/" + name + " => ../../" + name + "\n"
		write(name+"/go.mod", "module fixture.example/"+name+"\n\ngo 1.26\n")
		write(name+"/part.go", "package "+name+"\n")
		write(name+"/LICENSE", mit)
	}
	write("everywhere/inner/deep/deep.go", "package deep\n")
	write("everywhere/inner/LICENSE", "Redistribution and use in source and binary forms, by the inner authors.\n")
	write("everywhere/other/other.go", "package other\n")
	write("everywhere/other/LICENSE", "Not linked, so not shown.\n")
	write("sidecar/go.mod", "module github.com/urnetwork/sidecar\n\ngo 1.26\n")
	write("sidecar/core.go", "package sidecar\n")
	write("sidecar/LICENSE", "Copyright (c) 2026 Owner\n\nMozilla Public License Version 2.0\n")
	write("sidecar/NOTICE", "What is in here of others.\n")
	write("sidecar/third_party/tables/LICENSE", mit)
	write("sidecar/cli/go.mod", goMod+")\n"+replaces)
	makefile := "TARGETS ?= linux/amd64 windows/arm64\nENGINE_TARGETS ?= linux/amd64\nTUN_HELPER_TARGETS ?= darwin/arm64 windows/arm64\n"
	write("sidecar/cli/Makefile", makefile)
	urMain := "package main\n\nimport (\n\t_ \"fixture.example/everywhere\"\n\t_ \"fixture.example/everywhere/inner/deep\"\n\t_ \"github.com/urnetwork/sidecar\"\n)\n\nfunc main() {}\n"
	write("sidecar/cli/ur/main.go", urMain)
	write("sidecar/cli/ur/one_windows.go", "package main\n\nimport _ \"fixture.example/windows\"\n")
	write("sidecar/cli/ur/enclave.go", "//go:build ur_enclave\n\npackage main\n\nimport _ \"fixture.example/enclave\"\n")
	write("sidecar/cli/ur-engine/main.go", "//go:build ur_engine\n\npackage main\n\nimport _ \"fixture.example/engine\"\n\nfunc main() {}\n")
	write("sidecar/cli/ur-tun-helper/main_darwin.go", "package main\n\nimport _ \"fixture.example/helper\"\n\nfunc main() {}\n")
	write("sidecar/cli/ur-tun-helper/windows/main_windows.go", "package main\n\nimport _ \"fixture.example/service\"\n\nfunc main() {}\n")
	t.Chdir(filepath.Join(root, "sdk"))

	if err := writeUr(); err != nil {
		t.Fatal(err)
	}
	data, err := readUrList(filepath.Join(root, filepath.FromSlash(urListPath)))
	if err != nil {
		t.Fatal(err)
	}
	list := &licenseFile{}
	if err := json.Unmarshal(data, list); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	entries := map[string]*entry{}
	for _, e := range list.Entries {
		names = append(names, e.Name)
		entries[e.Name] = e
	}
	want := []string{"ur", "tables", "both", "fixture.example/enclave", "fixture.example/engine", "fixture.example/everywhere", "fixture.example/helper",
		"fixture.example/service", "fixture.example/windows", "Go standard library"}
	if !slices.Equal(names, want) {
		t.Fatalf("ur's list has %q, want %q", names, want)
	}
	if own := entries["ur"]; own.Spdx != "MPL-2.0" || own.Copyright != "Copyright (c) 2026 Owner" ||
		!strings.Contains(list.storedText(own), "Mozilla Public License") || !strings.Contains(list.storedText(own), "What is in here of others.") {
		t.Errorf("ur's own entry: %+v\n%s", own, list.storedText(own))
	}
	if part := entries["fixture.example/everywhere"]; part.Version != "v1.2.3" || !strings.Contains(list.storedText(part), "by the inner authors") ||
		strings.Contains(list.storedText(part), "Not linked") || !slices.Equal(part.Apps, urApps) {
		t.Errorf("a module with a license below its top: %+v\n%s", part, list.storedText(part))
	}
	if text := list.storedText(entries["tables"]); text != mit {
		t.Errorf("the text of a sidecar file: %q", text)
	}
	if err := run(urApp, "", ""); err != nil {
		t.Fatalf("a list just written is behind: %v", err)
	}
	if _, err := os.Stat("license.yml"); !os.IsNotExist(err) {
		t.Errorf("ur's list touched the apps': %v", err)
	}

	// the apps' list has none of what is ur's alone, and no app is called ur
	forApps, err := collectExtra()
	if err != nil {
		t.Fatal(err)
	}
	if len(forApps) != 2 || forApps[0].Name != "both" || !slices.Equal(forApps[0].Apps, []string{"linux"}) || !slices.Equal(forApps[1].Apps, allApps) {
		t.Errorf("the apps' extra entries: %+v", forApps)
	}

	for _, one := range []struct{ name, path, contents, before, want string }{
		{"ur's notice", "sidecar/NOTICE", "Something else.\n", "What is in here of others.\n", "ur: its text changed"},
		{"a module more", "sidecar/cli/ur/more.go", "package main\n\nimport _ \"fixture.example/unused\"\n", "package main\n", "missing fixture.example/unused v1.2.3"},
		{"a module less", "sidecar/cli/ur/one_windows.go", "package main\n", "package main\n\nimport _ \"fixture.example/windows\"\n", "stale fixture.example/windows v1.2.3"},
		{"a system less", "sidecar/cli/Makefile", strings.Replace(makefile, " windows/arm64", "", 1), makefile, "stale fixture.example/windows v1.2.3"},
		{"a notice of extra.yml", "sdk/licenses/extra.yml", strings.Replace(extraYml, "apps: [ur],", "apps: [ur], notice: Say this.,", 1), extraYml, "tables 1: changed"},
		{"a Makefile without a list", "sidecar/cli/Makefile", "TARGETS ?= linux/amd64\n", makefile, "has no ENGINE_TARGETS"},
		{"a license that isn't allowed", "windows/LICENSE", "GNU GENERAL PUBLIC LICENSE\n", mit, "license policy"},
		{"a module without a license", "windows/LICENSE", "", mit, "fixture.example/windows"},
	} {
		write(one.path, one.contents)
		if err := run(urApp, "", ""); err == nil || !strings.Contains(err.Error(), one.want) {
			t.Errorf("%s: %v, want %q", one.name, err, one.want)
		}
		write(one.path, one.before)
		if err := run(urApp, "", ""); err != nil {
			t.Fatalf("after %s: %v", one.name, err)
		}
	}
	for name, spoil := range map[string]func(path string) error{
		"no file":      os.Remove,
		"a cut file":   func(path string) error { return os.Truncate(path, 40) },
		"no gzip file": func(path string) error { return os.WriteFile(path, data, 0o644) },
	} {
		if err := spoil(filepath.Join(root, filepath.FromSlash(urListPath))); err != nil {
			t.Fatal(err)
		}
		if err := run(urApp, "", ""); err == nil || !strings.Contains(err.Error(), "go run ./licenses -ur") {
			t.Errorf("%s: %v", name, err)
		}
		if err := writeUr(); err != nil {
			t.Fatal(err)
		}
	}
}

// Unicode's terms pass in ur's list in one entry, with both notices whole, and in no other.
func TestCheckPolicyUrUnicode(t *testing.T) {
	const mit = "Permission is hereby granted, free of charge, to any person obtaining a copy of this software."
	whole := strings.Join([]string{mit, unicode17License, unicodeDFS2016License}, licenseFileSeparator)
	tables := entry{Name: urUnicodeName, Kind: "data", Origin: "extra", Apps: []string{"ur"}, Spdx: "MIT AND Unicode-3.0 AND Unicode-DFS-2016"}
	for _, one := range []struct {
		name   string
		change func(e *entry) string
		ok     bool
	}{
		{"as it is", func(e *entry) string { return whole }, true},
		{"one notice", func(e *entry) string { return mit + licenseFileSeparator + unicode17License }, false},
		{"a changed notice", func(e *entry) string { return strings.Replace(whole, "AS IS", "AS WAS", 1) }, false},
		{"no MIT notice", func(e *entry) string { return unicode17License + licenseFileSeparator + unicodeDFS2016License }, false},
		{"a shorter expression", func(e *entry) string { e.Spdx = "MIT AND Unicode-3.0"; return whole }, false},
		{"another name", func(e *entry) string { e.Name = "tables"; return whole }, false},
		{"an app's", func(e *entry) string { e.Apps = []string{"linux"}; return whole }, false},
	} {
		e := tables
		text := one.change(&e)
		if err := checkPolicy([]*entry{&e}, func(*entry) string { return text }); (err == nil) != one.ok {
			t.Errorf("%s: %v", one.name, err)
		}
	}
}
