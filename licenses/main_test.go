package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPolicyExpressionAllowed(t *testing.T) {
	cases := []struct {
		expression   string
		linuxDynamic bool
		allowed      bool
	}{
		{"MIT", false, true},
		{"Apache-2.0 AND MIT", false, true},
		{"(Apache-2.0 AND MIT)", false, true},
		{"Apache-2.0 OR MIT", false, true},
		{"MIT OR GPL-3.0-only", false, true},
		{"MIT AND GPL-3.0-only", false, false},
		{"GPL-2.0-only", false, false},
		{"GPL-2.0+", false, false},
		{"AGPL-3.0-or-later", false, false},
		{"SSPL-1.0", false, false},
		{"CC-BY-NC-4.0", false, false},
		{"CC-BY-SA-4.0", false, false},
		{"GPL-2.0-only WITH Classpath-exception-2.0", false, false},
		{"LGPL-2.1-or-later", false, false},
		{"LGPL-2.1-or-later", true, true},
		{"LGPL-2.1-only OR MPL-1.1", false, true},
		{"EPL-1.0", false, false},
		{"Unicode-3.0", false, false},
		{"Unicode-DFS-2016", false, false},
		{"LicenseRef-Android-SDK", false, true},
		{"LicenseRef-Something-Unreviewed", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		allowed, bad := policyExpressionAllowed(c.expression, c.linuxDynamic)
		if allowed != c.allowed {
			t.Errorf("%q (linux dynamic %v): allowed %v, want %v (bad %v)", c.expression, c.linuxDynamic, allowed, c.allowed, bad)
		}
	}
}

func TestCheckPolicy(t *testing.T) {
	text := map[*entry]string{}
	textOf := func(e *entry) string { return text[e] }
	add := func(e *entry, t string) *entry {
		text[e] = t
		return e
	}

	ok := []*entry{
		add(&entry{Name: "a", Origin: "go", Apps: []string{"android"}, Spdx: "MIT"}, "MIT License\n\nPermission is hereby granted"),
		// MPL and LGPL texts mention the GPL; that is not a GPL license
		add(&entry{Name: "b", Origin: "go", Apps: []string{"android"}, Spdx: "MPL-2.0"}, "Mozilla Public License Version 2.0\n... GNU General Public License ..."),
		add(&entry{Name: "c", Origin: "extra", Apps: []string{"linux"}, Spdx: "LGPL-2.1-or-later"}, "GNU LESSER GENERAL PUBLIC LICENSE\nVersion 2.1"),
	}
	if err := checkPolicy(ok, textOf); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []*entry{
		// a permissive package.json field over a GPL text
		add(&entry{Name: "gpl-text", Origin: "npm-web", Apps: []string{"web"}, Spdx: "MIT"}, "GNU GENERAL PUBLIC LICENSE\nVersion 3, 29 June 2007"),
		add(&entry{Name: "agpl", Origin: "npm-web", Apps: []string{"web"}, Spdx: "AGPL-3.0-only"}, "GNU AFFERO GENERAL PUBLIC LICENSE"),
		// LGPL linked statically into a mobile app
		add(&entry{Name: "lgpl-static", Origin: "go", Apps: []string{"android"}, Spdx: "LGPL-3.0-only"}, "GNU LESSER GENERAL PUBLIC LICENSE"),
		// unidentified
		add(&entry{Name: "unknown", Origin: "npm-web", Apps: []string{"web"}}, "Some license"),
		// a GPL notice with no license title
		add(&entry{Name: "gpl-notice", Origin: "go", Apps: []string{"linux"}, Spdx: "MIT"}, "Copyright 2020 X\n\nThis program is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License as published by the Free Software Foundation"),
	} {
		err := checkPolicy([]*entry{bad}, textOf)
		if err == nil || !strings.Contains(err.Error(), bad.Name) {
			t.Errorf("%s: want a policy failure, got %v", bad.Name, err)
		}
	}
}

// The official notice copied with the Unicode 17.0.0 character data.
const unicode17License = `UNICODE LICENSE V3

COPYRIGHT AND PERMISSION NOTICE

Copyright © 1991-2026 Unicode, Inc.

NOTICE TO USER: Carefully read the following legal agreement. BY
DOWNLOADING, INSTALLING, COPYING OR OTHERWISE USING DATA FILES, AND/OR
SOFTWARE, YOU UNEQUIVOCALLY ACCEPT, AND AGREE TO BE BOUND BY, ALL OF THE
TERMS AND CONDITIONS OF THIS AGREEMENT. IF YOU DO NOT AGREE, DO NOT
DOWNLOAD, INSTALL, COPY, DISTRIBUTE OR USE THE DATA FILES OR SOFTWARE.

Permission is hereby granted, free of charge, to any person obtaining a
copy of data files and any associated documentation (the "Data Files") or
software and any associated documentation (the "Software") to deal in the
Data Files or Software without restriction, including without limitation
the rights to use, copy, modify, merge, publish, distribute, and/or sell
copies of the Data Files or Software, and to permit persons to whom the
Data Files or Software are furnished to do so, provided that either (a)
this copyright and permission notice appear with all copies of the Data
Files or Software, or (b) this copyright and permission notice appear in
associated Documentation.

THE DATA FILES AND SOFTWARE ARE PROVIDED "AS IS", WITHOUT WARRANTY OF ANY
KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT OF
THIRD PARTY RIGHTS.

IN NO EVENT SHALL THE COPYRIGHT HOLDER OR HOLDERS INCLUDED IN THIS NOTICE
BE LIABLE FOR ANY CLAIM, OR ANY SPECIAL INDIRECT OR CONSEQUENTIAL DAMAGES,
OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS,
WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION,
ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THE DATA
FILES OR SOFTWARE.

Except as contained in this notice, the name of a copyright holder shall
not be used in advertising or otherwise to promote the sale, use or other
dealings in these Data Files or Software without prior written
authorization of the copyright holder.
`

// The notice in the locked regex-syntax 0.8.11 generated-table sources.
const unicodeDFS2016License = `UNICODE, INC. LICENSE AGREEMENT - DATA FILES AND SOFTWARE

Unicode Data Files include all data files under the directories
http://www.unicode.org/Public/, http://www.unicode.org/reports/,
http://www.unicode.org/cldr/data/, http://source.icu-project.org/repos/icu/, and
http://www.unicode.org/utility/trac/browser/.

Unicode Data Files do not include PDF online code charts under the
directory http://www.unicode.org/Public/.

Software includes any source code published in the Unicode Standard
or under the directories
http://www.unicode.org/Public/, http://www.unicode.org/reports/,
http://www.unicode.org/cldr/data/, http://source.icu-project.org/repos/icu/, and
http://www.unicode.org/utility/trac/browser/.

NOTICE TO USER: Carefully read the following legal agreement.
BY DOWNLOADING, INSTALLING, COPYING OR OTHERWISE USING UNICODE INC.'S
DATA FILES ("DATA FILES"), AND/OR SOFTWARE ("SOFTWARE"),
YOU UNEQUIVOCALLY ACCEPT, AND AGREE TO BE BOUND BY, ALL OF THE
TERMS AND CONDITIONS OF THIS AGREEMENT.
IF YOU DO NOT AGREE, DO NOT DOWNLOAD, INSTALL, COPY, DISTRIBUTE OR USE
THE DATA FILES OR SOFTWARE.

COPYRIGHT AND PERMISSION NOTICE

Copyright © 1991-2018 Unicode, Inc. All rights reserved.
Distributed under the Terms of Use in http://www.unicode.org/copyright.html.

Permission is hereby granted, free of charge, to any person obtaining
a copy of the Unicode data files and any associated documentation
(the "Data Files") or Unicode software and any associated documentation
(the "Software") to deal in the Data Files or Software
without restriction, including without limitation the rights to use,
copy, modify, merge, publish, distribute, and/or sell copies of
the Data Files or Software, and to permit persons to whom the Data Files
or Software are furnished to do so, provided that either
(a) this copyright and permission notice appear with all copies
of the Data Files or Software, or
(b) this copyright and permission notice appear in associated
Documentation.

THE DATA FILES AND SOFTWARE ARE PROVIDED "AS IS", WITHOUT WARRANTY OF
ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE
WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND
NONINFRINGEMENT OF THIRD PARTY RIGHTS.
IN NO EVENT SHALL THE COPYRIGHT HOLDER OR HOLDERS INCLUDED IN THIS
NOTICE BE LIABLE FOR ANY CLAIM, OR ANY SPECIAL INDIRECT OR CONSEQUENTIAL
DAMAGES, OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE,
DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER
TORTIOUS ACTION, ARISING OUT OF OR IN CONNECTION WITH THE USE OR
PERFORMANCE OF THE DATA FILES OR SOFTWARE.

Except as contained in this notice, the name of a copyright holder
shall not be used in advertising or otherwise to promote the sale,
use or other dealings in these Data Files or Software without prior
written authorization of the copyright holder.
`

func TestDetectUnicodeSpdx(t *testing.T) {
	const mit = "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy of this software."
	const mpl = "Mozilla Public License Version 2.0"
	for _, test := range []struct {
		name string
		text string
		want string
	}{
		{"official notice", unicode17License, "Unicode-3.0"},
		{"missing heading", strings.TrimPrefix(unicode17License, "UNICODE LICENSE V3\n\n"), "Unicode-3.0"},
		{"historical notice", unicodeDFS2016License, "Unicode-DFS-2016"},
		{"standalone MIT", mit, "MIT"},
		{"MPL and Unicode", mpl + licenseFileSeparator + unicode17License, "MPL-2.0 AND Unicode-3.0"},
		{"MIT and Unicode", mit + licenseFileSeparator + unicode17License, "MIT AND Unicode-3.0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := detectSpdx(test.text); got != test.want {
				t.Errorf("detectSpdx = %q, want %q", got, test.want)
			}
		})
	}
}

// The local engine's library holds code with Unicode's data. The reviewed components pass with those terms and no other
// entry does.
func TestCheckPolicyLocalEngineUnicode(t *testing.T) {
	const mit = "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy of this software."
	engine := entry{
		Name: "unicode-normalization (in LiteRT-LM)", Version: "v0.21.0", Kind: "software", Origin: "extra",
		Apps: []string{"android", "apple"}, Spdx: "MIT AND Unicode-3.0",
	}
	text := mit + "\n-----\n\n" + unicode17License
	for _, test := range []struct {
		name      string
		edit      func(*entry)
		text      string
		wantError string
	}{
		{"as reviewed", func(e *entry) {}, text, ""},
		{"another component", func(e *entry) { e.Name = "fixture (in LiteRT-LM)" }, text, "only for the reviewed Sidecar Go module entry"},
		{"another app", func(e *entry) { e.Apps = []string{"linux"} }, text, "only for the reviewed Sidecar Go module entry"},
		{"terms the text lacks", func(e *entry) {}, mit, "have to name Unicode-3.0"},
		{"terms left out of the expression", func(e *entry) { e.Spdx = "MIT" }, text, "have to name Unicode-3.0"},
		{"a forbidden licence beside them", func(e *entry) { e.Spdx = "GPL-2.0-only AND Unicode-3.0" }, text, "GPL-2.0-only"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := engine
			test.edit(&e)
			err := checkPolicy([]*entry{&e}, func(*entry) string { return test.text })
			if test.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("checkPolicy = %v, want an error containing %q", err, test.wantError)
			}
		})
	}
}

func TestCheckPolicySidecarUnicode(t *testing.T) {
	const mpl = "Mozilla Public License Version 2.0\n\nThis license refers to the GNU General Public License."
	const stockNotice = `The verifier is under the Apache License, Version 2.0.

MIT License

Permission is hereby granted, free of charge, to any person obtaining a copy of this software.`
	const notice = stockNotice + `

Redistribution and use in source and binary forms are permitted. Neither the name of the fixture
nor the names of its contributors may be used to endorse derived products.`
	const currentAttribution = "\n\nThe Unicode character data is covered by LICENSE-UNICODE."
	const historicalAttribution = "\nThe alias data is covered by LICENSE-UNICODE-DFS-2016."
	directory := t.TempDir()
	for name, content := range map[string]string{
		"LICENSE":                  mpl,
		"LICENSE-UNICODE":          unicode17License,
		"LICENSE-UNICODE-DFS-2016": unicodeDFS2016License,
		"NOTICE":                   notice + currentAttribution + historicalAttribution,
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, err := readModuleLicenseFiles(directory, "github.com/urnetwork/sidecar")
	if err != nil {
		t.Fatal(err)
	}
	const wantWithoutHistorical = "Apache-2.0 AND MIT AND BSD-3-Clause AND MPL-2.0 AND Unicode-3.0"
	const wantSpdx = wantWithoutHistorical + " AND Unicode-DFS-2016"
	sidecar := entry{
		Name:   "github.com/urnetwork/sidecar",
		Kind:   "software",
		Origin: "go",
		Apps:   []string{"android", "apple", "windows", "linux", "web", "extension"},
		Url:    "https://github.com/urnetwork/sidecar",
		Spdx:   detectSpdx(text),
	}
	if sidecar.Spdx != wantSpdx {
		t.Fatalf("Sidecar license expression = %q, want %q", sidecar.Spdx, wantSpdx)
	}
	check := func(t *testing.T, e entry, text string, wantError string) {
		t.Helper()
		err := checkPolicy([]*entry{&e}, func(*entry) string { return text })
		if wantError == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), wantError) {
			t.Errorf("checkPolicy = %v, want an error containing %q", err, wantError)
		}
	}
	check(t, sidecar, text, "")
	check(t, sidecar, normalizeText(text), "")
	withoutHistorical := strings.Replace(text, strings.TrimSpace(unicodeDFS2016License)+licenseFileSeparator, "", 1)
	stockText := mpl + licenseFileSeparator + stockNotice
	stock := sidecar
	stock.Spdx = "Apache-2.0 AND MIT AND MPL-2.0"
	check(t, stock, normalizeText(stockText), "")

	for _, test := range []struct {
		name string
		edit func(*entry)
	}{
		{"different module", func(e *entry) { e.Name = "fixture.example/sidecar" }},
		{"different origin", func(e *entry) { e.Origin = "extra" }},
		{"different kind", func(e *entry) { e.Kind = "data" }},
		{"different version", func(e *entry) { e.Version = "v1.0.0" }},
		{"different URL", func(e *entry) { e.Url = "https://fixture.example/sidecar" }},
		{"different apps", func(e *entry) { e.Apps = []string{"linux"} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := sidecar
			test.edit(&e)
			check(t, e, text, "only for the reviewed Sidecar Go module entry")
		})
	}

	withoutUnicode := mpl + licenseFileSeparator + notice + currentAttribution
	historicalOnly := mpl + licenseFileSeparator + unicodeDFS2016License
	unicodeWithoutMPL := unicode17License + licenseFileSeparator + unicodeDFS2016License
	for _, test := range []struct {
		name      string
		text      string
		spdx      string
		wantError string
	}{
		{"missing Unicode document", withoutUnicode, wantSpdx, "exact LICENSE-UNICODE document"},
		{"NOTICE points to missing document", withoutUnicode, detectSpdx(withoutUnicode), "exact LICENSE-UNICODE document"},
		{"NOTICE names only the embedded asset", stockText + "\n\nThe Sidecar embeds testdata/rg/unicode17.bin.", stock.Spdx, "exact LICENSE-UNICODE document"},
		{"SPDX claims only the historical notice", stockText, stock.Spdx + " OR Unicode-DFS-2016", "exact LICENSE-UNICODE document"},
		{"edited Unicode document", strings.Replace(text, "1991-2026", "1991-2025", 1), wantSpdx, "exact LICENSE-UNICODE document"},
		{"truncated Unicode document", strings.Replace(text, "authorization of the copyright holder.", "", 1), wantSpdx, "exact LICENSE-UNICODE document"},
		{"unbounded Unicode document", strings.Replace(text, licenseFileSeparator+"UNICODE LICENSE V3", "\n\nUNICODE LICENSE V3", 1), wantSpdx, "exact LICENSE-UNICODE document"},
		{"duplicate Unicode document", text + licenseFileSeparator + unicode17License, wantSpdx, "exact LICENSE-UNICODE document"},
		{"standalone Unicode document", unicode17License, "Unicode-3.0", "exact LICENSE-UNICODE-DFS-2016 document"},
		{"paired notices without MPL", unicodeWithoutMPL, detectSpdx(unicodeWithoutMPL), "including MPL-2.0"},
		{"historical document without UCD 17", historicalOnly, detectSpdx(historicalOnly), "exact LICENSE-UNICODE document"},
		{"edited historical document", strings.Replace(text, "1991-2018", "1991-2019", 1), wantSpdx, "exact LICENSE-UNICODE-DFS-2016 document"},
		{"NOTICE points to missing historical document", withoutHistorical, wantWithoutHistorical, "exact LICENSE-UNICODE-DFS-2016 document"},
		{"removed historical document, reference and SPDX term", strings.TrimSuffix(withoutHistorical, historicalAttribution), wantWithoutHistorical, "exact LICENSE-UNICODE-DFS-2016 document"},
		{"stale historical attribution", text, wantWithoutHistorical, "joined by AND"},
		{"stale MIT label", text, "MIT", "joined by AND"},
		{"omitted BSD term", text, strings.Replace(wantSpdx, "BSD-3-Clause AND ", "", 1), "joined by AND"},
		{"OR shortcut", text, "MIT OR Unicode-3.0", "joined by AND"},
		{"additional nonpermissive term", text, wantSpdx + " AND GPL-3.0-only", "joined by AND"},
		{"forbidden title in a later document", text + licenseFileSeparator + "GNU GENERAL PUBLIC LICENSE\nVersion 3", wantSpdx, "license text is GNU GENERAL PUBLIC LICENSE"},
		{"forbidden notice in full text", text + "\nLicensed under the terms of the GNU General Public License as published by the FSF.", wantSpdx, "license text carries a GPL notice"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := sidecar
			e.Spdx = test.spdx
			check(t, e, test.text, test.wantError)
		})
	}
}

func TestReadSidecarUnicodeAssetRequiresBothNotices(t *testing.T) {
	const asset = "testdata/rg/unicode17.bin"
	for _, test := range []struct {
		name      string
		files     map[string]string
		wantSpdx  string
		wantError string
	}{
		{"stock without the asset", nil, "MPL-2.0", ""},
		{"asset without either notice", map[string]string{asset: "fixture"}, "", asset + " requires the reviewed LICENSE-UNICODE notice"},
		{"asset without the historical notice", map[string]string{asset: "fixture", "LICENSE-UNICODE": unicode17License}, "", asset + " requires the reviewed LICENSE-UNICODE-DFS-2016 notice"},
		{"asset without the current notice", map[string]string{asset: "fixture", "LICENSE-UNICODE-DFS-2016": unicodeDFS2016License}, "", asset + " requires the reviewed LICENSE-UNICODE notice"},
		{"asset with both notices", map[string]string{asset: "fixture", "LICENSE-UNICODE": unicode17License, "LICENSE-UNICODE-DFS-2016": unicodeDFS2016License}, "MPL-2.0 AND Unicode-3.0 AND Unicode-DFS-2016", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.WriteFile(filepath.Join(directory, "LICENSE"), []byte("Mozilla Public License Version 2.0"), 0o644); err != nil {
				t.Fatal(err)
			}
			for name, text := range test.files {
				path := filepath.Join(directory, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			text, err := readModuleLicenseFiles(directory, "github.com/urnetwork/sidecar")
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Errorf("readModuleLicenseFiles = %v, want an error containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := detectSpdx(text); got != test.wantSpdx {
				t.Errorf("detectSpdx = %q, want %q", got, test.wantSpdx)
			}
		})
	}
}

func TestReadSidecarUnicodeLicenseFiles(t *testing.T) {
	for _, test := range []struct {
		name      string
		filename  string
		text      string
		wantError string
	}{
		{"forged separator", "LICENSE-UNICODE", unicode17License + licenseFileSeparator + "Extra text.", "does not match the reviewed Unicode-3.0 notice"},
		{"swapped notices", "LICENSE-UNICODE", unicodeDFS2016License, "does not match the reviewed Unicode-3.0 notice"},
		{"changed historical bytes", "LICENSE-UNICODE-DFS-2016", unicodeDFS2016License + "\n", "does not match the reviewed Unicode-DFS-2016 notice"},
		{"historical notice inline", "NOTICE", unicodeDFS2016License, "the Unicode-DFS-2016 notice must be in LICENSE-UNICODE-DFS-2016"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.WriteFile(filepath.Join(directory, test.filename), []byte(test.text), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := readModuleLicenseFiles(directory, "github.com/urnetwork/sidecar")
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("readModuleLicenseFiles = %v, want an error containing %q", err, test.wantError)
			}
		})
	}
}

// The catalog's own compressed copy is named license_data.json.gz, which the license file pattern
// takes for a license. Reading it put 81 KB of gzip into the sdk's own entry as its license text,
// on the first regeneration after the file was added.
func TestReadLicenseFilesSkipsTheCatalogItself(t *testing.T) {
	directory := t.TempDir()
	const licenseText = "the license text"
	for name, content := range map[string]string{
		"LICENSE":              licenseText,
		"license.go":           "package code",
		"license.yml":          "entries: []",
		"license_data.json":    "{}",
		"license_data.json.gz": "\x1f\x8b\x08 compressed",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, err := readLicenseFiles(directory)
	if err != nil {
		t.Fatal(err)
	}
	if text != licenseText {
		t.Fatalf("read %q, want only %q", text, licenseText)
	}
}

// A module go.mod replaces with a directory is read from a checkout, whose
// NOTICE can change while the module's version stays the same: -check fails on
// that, naming the module, until the catalog is regenerated. The SDK's own
// checkout counts as one. The texts of a module from the module cache, whose
// files go.sum pins, and of the Go standard library are not compared (QD-1455).
func TestLicenseCheckComparesReplacedModuleTexts(t *testing.T) {
	oldTargets, oldSdk, oldRepo, oldRoot, oldMmm, oldExtra, oldOffline := goTargets, sdkDir, sdkRepoDir, rootDir, mmmDir, extra, offline
	t.Cleanup(func() {
		goTargets, sdkDir, sdkRepoDir, rootDir, mmmDir, extra, offline = oldTargets, oldSdk, oldRepo, oldRoot, oldMmm, oldExtra, oldOffline
	})
	goTargets = []goTarget{{dir: ".", env: []string{"CGO_ENABLED=0"}, packages: []string{"."}, apps: []string{"linux"}}}

	root := t.TempDir()
	write := func(path string, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// fixture.example/pinned comes from a module proxy on disk into the test's
	// own module cache, checked against go.sum as any module is. go.sum's h1
	// hash is dirhash's: the SHA-256 of one line per file, in name order, of the
	// file's SHA-256 and its name.
	hash1 := func(nameContents map[string]string) string {
		summary := sha256.New()
		for _, name := range slices.Sorted(maps.Keys(nameContents)) {
			fmt.Fprintf(summary, "%x  %s\n", sha256.Sum256([]byte(nameContents[name])), name)
		}
		return "h1:" + base64.StdEncoding.EncodeToString(summary.Sum(nil))
	}
	pinnedGoMod := "module fixture.example/pinned\n\ngo 1.26\n"
	pinnedLicense := "MIT License\n\nCopyright (c) 2026 Pinned Fixture Authors\n\nPermission is hereby granted, free of charge, to any person obtaining a copy of the pinned fixture.\n"
	pinnedZipNameContents := map[string]string{
		"fixture.example/pinned@v1.0.0/go.mod":    pinnedGoMod,
		"fixture.example/pinned@v1.0.0/pinned.go": "package pinned\n",
		"fixture.example/pinned@v1.0.0/LICENSE":   pinnedLicense,
	}
	var pinnedZip bytes.Buffer
	zipWriter := zip.NewWriter(&pinnedZip)
	for _, name := range slices.Sorted(maps.Keys(pinnedZipNameContents)) {
		fileWriter, err := zipWriter.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(fileWriter, pinnedZipNameContents[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	proxyDir := filepath.Join(root, "proxy")
	versionDir := filepath.Join(proxyDir, "fixture.example", "pinned", "@v")
	write(filepath.Join(versionDir, "list"), "v1.0.0\n")
	write(filepath.Join(versionDir, "v1.0.0.info"), `{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}`)
	write(filepath.Join(versionDir, "v1.0.0.mod"), pinnedGoMod)
	write(filepath.Join(versionDir, "v1.0.0.zip"), pinnedZip.String())

	sdk := filepath.Join(root, "sdk")
	write(filepath.Join(sdk, "go.mod"), "module github.com/urnetwork/sdk\n\ngo 1.26\n\nrequire (\n\tfixture.example/pinned v1.0.0\n\tfixture.example/sibling v1.2.0\n)\n\nreplace fixture.example/sibling => ../sibling\n")
	write(filepath.Join(sdk, "go.sum"), "fixture.example/pinned v1.0.0 "+hash1(pinnedZipNameContents)+"\nfixture.example/pinned v1.0.0/go.mod "+hash1(map[string]string{"go.mod": pinnedGoMod})+"\n")
	// every build links the standard library, which gives its entry the apps
	write(filepath.Join(sdk, "sdk.go"), "package sdk\n\nimport (\n\t_ \"errors\"\n\n\t_ \"fixture.example/pinned\"\n\t_ \"fixture.example/sibling\"\n)\n")
	write(filepath.Join(sdk, "LICENSE"), "Mozilla Public License Version 2.0\n\nThe sdk fixture's license.\n")
	write(filepath.Join(sdk, "licenses", "extra.yml"), "{}\n")
	sibling := filepath.Join(root, "sibling")
	write(filepath.Join(sibling, "go.mod"), "module fixture.example/sibling\n\ngo 1.26\n")
	write(filepath.Join(sibling, "sibling.go"), "package sibling\n")
	write(filepath.Join(sibling, "LICENSE"), "MIT License\n\nCopyright (c) 2026 Sibling Fixture Authors\n\nPermission is hereby granted, free of charge, to any person obtaining a copy of the sibling fixture.\n")
	notice := "The sibling fixture includes a vendored file under the MIT license above.\n"
	write(filepath.Join(sibling, "NOTICE"), notice)

	// go list reaches only the proxy on disk, and with -mod=readonly a module
	// go.sum does not hash is an error rather than a checksum database lookup
	t.Setenv("GOENV", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "-mod=readonly -modcacherw")
	t.Setenv("GOMODCACHE", filepath.Join(root, "modcache"))
	t.Setenv("GOPROXY", (&url.URL{Scheme: "file", Path: filepath.ToSlash(proxyDir)}).String())
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GONOPROXY", "")
	t.Chdir(sdk)

	regenerate := func() {
		t.Helper()
		if err := run("", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	check := func() error {
		return run("sdk", "", "")
	}
	regenerate()

	// positive controls: which entries are read from a checkout, and a fresh
	// catalog passes
	entries, err := collectGo()
	if err != nil {
		t.Fatal(err)
	}
	nameLocalDirs := map[string]string{}
	for _, e := range entries {
		nameLocalDirs[e.Name] = e.localDir
	}
	wantNameLocalDirs := map[string]string{
		"github.com/urnetwork/sdk": sdk,
		"fixture.example/sibling":  sibling,
		"fixture.example/pinned":   "",
		"Go standard library":      "",
	}
	if !maps.Equal(nameLocalDirs, wantNameLocalDirs) {
		t.Fatalf("go entries' checkouts = %v, want %v", nameLocalDirs, wantNameLocalDirs)
	}
	if err := check(); err != nil {
		t.Fatalf("a fresh catalog fails -check: %v", err)
	}

	// the sibling's NOTICE changes, its version v1.2.0 does not
	changedNotice := notice + "It also includes a second vendored file, whose license asks for this line.\n"
	write(filepath.Join(sibling, "NOTICE"), changedNotice)
	err = check()
	if err == nil || !strings.Contains(err.Error(), "go fixture.example/sibling v1.2.0: license text changed in "+sibling) {
		t.Fatalf("a replaced module's changed NOTICE passed -check: %v", err)
	}
	for _, other := range []string{"fixture.example/pinned", "github.com/urnetwork/sdk", "Go standard library"} {
		if strings.Contains(err.Error(), other) {
			t.Fatalf("-check named %s, whose text did not change: %v", other, err)
		}
	}
	regenerate()
	if err := check(); err != nil {
		t.Fatalf("the regenerated catalog fails -check: %v", err)
	}
	// texts compare as normalizeText writes them: line endings and trailing
	// blanks are not a change
	write(filepath.Join(sibling, "NOTICE"), strings.ReplaceAll(changedNotice, "\n", "  \r\n"))
	if err := check(); err != nil {
		t.Fatalf("a NOTICE that differs only in line endings fails -check: %v", err)
	}

	// the SDK's own checkout is read like a sibling's
	write(filepath.Join(sdk, "NOTICE"), "The sdk fixture includes a vendored file.\n")
	err = check()
	if err == nil || !strings.Contains(err.Error(), "go github.com/urnetwork/sdk: license text changed in "+sdk) {
		t.Fatalf("the SDK's own changed NOTICE passed -check: %v", err)
	}
	if err := os.Remove(filepath.Join(sdk, "NOTICE")); err != nil {
		t.Fatal(err)
	}
	if err := check(); err != nil {
		t.Fatalf("the SDK's restored NOTICE fails -check: %v", err)
	}

	// the cached module's and the standard library's stored texts differ from
	// their files, and -check reads neither
	catalogPath := filepath.Join(sdk, "license.yml")
	catalog, err := readLicenseFile(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range catalog.Entries {
		e.text = catalog.storedText(e)
		if e.Name == "fixture.example/pinned" || e.Name == "Go standard library" {
			e.text += "\nA line the module's own files do not have.\n"
		}
	}
	if err := catalog.write(catalogPath); err != nil {
		t.Fatal(err)
	}
	catalog, err = readLicenseFile(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range catalog.Entries {
		if e.Name == "fixture.example/pinned" && catalog.storedText(e) == normalizeText(pinnedLicense) {
			t.Fatal("the catalog still holds the cached module's own text")
		}
	}
	if err := check(); err != nil {
		t.Fatalf("-check compared a text go.sum pins: %v", err)
	}
}
