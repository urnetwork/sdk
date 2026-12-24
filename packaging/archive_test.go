// SPDX-License-Identifier: MPL-2.0
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type archiveEntry struct {
	name string
	mode fs.FileMode
	body string
}

// writeZip keeps every entry name exactly as given, separators included.
func writeZip(t *testing.T, archive string, entries ...archiveEntry) string {
	t.Helper()
	f, err := os.Create(archive)
	must(err)
	z := zip.NewWriter(f)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.mode != 0 {
			header.SetMode(entry.mode)
		}
		w, err := z.CreateHeader(header)
		must(err)
		_, err = w.Write([]byte(entry.body))
		must(err)
	}
	must(z.Close())
	must(f.Close())
	return archive
}

func writeTarGz(t *testing.T, archive string, entries ...archiveEntry) string {
	t.Helper()
	f, err := os.Create(archive)
	must(err)
	g := gzip.NewWriter(f)
	w := tar.NewWriter(g)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: 0644, Size: int64(len(entry.body)), Typeflag: tar.TypeReg}
		if entry.mode&os.ModeSymlink != 0 {
			header = &tar.Header{Name: entry.name, Mode: 0644, Typeflag: tar.TypeSymlink, Linkname: entry.body}
		}
		must(w.WriteHeader(header))
		if header.Typeflag == tar.TypeReg {
			_, err = w.Write([]byte(entry.body))
			must(err)
		}
	}
	must(w.Close())
	must(g.Close())
	must(f.Close())
	return archive
}

// The Windows runtime ZIP is written by PowerShell 5.1's Compress-Archive,
// which separates directories with backslashes.
func TestWindowsRuntimeZipWithBackslashNames(t *testing.T) {
	t.Setenv("WINDOWS_BUILD_ARCHITECTURES", "amd64,arm64")
	base := t.TempDir()
	archive := writeZip(t, filepath.Join(base, "sdk.zip"),
		archiveEntry{name: `windows\`},
		archiveEntry{name: `windows\amd64\`},
		archiveEntry{name: `windows\amd64\URnetworkSdk.dll`, body: "new-amd64"},
		archiveEntry{name: `windows\amd64\urnetwork_sdk.h`, body: "header"},
		archiveEntry{name: `windows\arm64\URnetworkSdk.dll`, body: "new-arm64"},
	)
	destination := filepath.Join(base, "out")
	if message := panicMessage(func() { stageWindowsRuntime(archive, destination, time.Now().Add(-time.Minute)) }); message != "" {
		t.Fatal(message)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if got := string(read(filepath.Join(destination, "windows", arch, "URnetworkSdk.dll"))); got != "new-"+arch {
			t.Fatalf("%s runtime %q", arch, got)
		}
	}
	entries := zipFiles(archive)
	if len(entries) != 3 || string(entries["windows/amd64/urnetwork_sdk.h"]) != "header" {
		t.Fatalf("entries %v", entries)
	}
}

// Every reader checks the name it returns, not the spelling in the archive.
func TestArchivesRefuseUnsafeNames(t *testing.T) {
	readers := map[string]func(entry ...archiveEntry){
		"zip": func(entries ...archiveEntry) {
			zipFiles(writeZip(t, filepath.Join(t.TempDir(), "a.zip"), entries...))
		},
		"tar": func(entries ...archiveEntry) {
			tarFiles(writeTarGz(t, filepath.Join(t.TempDir(), "a.tar.gz"), entries...))
		},
		"xcframework": func(entries ...archiveEntry) {
			header := archiveEntry{name: "URnetworkSdk.xcframework/ios-arm64/URnetworkSdk.framework/Headers/Sdk.objc.h", body: "openSocket:"}
			validateXCFramework(writeZip(t, filepath.Join(t.TempDir(), "x.zip"), append(entries, header)...))
		},
	}
	for kind, readArchive := range readers {
		if message := panicMessage(func() { readArchive(archiveEntry{name: "a/b", body: "x"}) }); message != "" {
			t.Fatalf("%s refused a safe name: %s", kind, message)
		}
		for _, name := range []string{
			"../x", "a/../../x", "/x",
			`..\x`, `..\..\x`, `a\..\..\x`, `a/..\../x`,
			`\x`, `\\server\share\x`,
			`C:\x`, `C:x`, `c:/x`, `a\C:\x`, `a/b:stream`,
		} {
			if message := panicMessage(func() { readArchive(archiveEntry{name: name, body: "x"}) }); !strings.Contains(message, "unsafe archive path") {
				t.Errorf("%s %q: %q", kind, name, message)
			}
		}
	}
	for kind, readArchive := range map[string]func(entry ...archiveEntry){"zip": readers["zip"], "tar": readers["tar"]} {
		if panicMessage(func() { readArchive(archiveEntry{name: `a\link`, mode: os.ModeSymlink | 0777, body: "/etc/passwd"}) }) == "" {
			t.Errorf("%s: link accepted", kind)
		}
		// two spellings of one path would let the second replace the first
		if message := panicMessage(func() {
			readArchive(archiveEntry{name: "a/b", body: "1"}, archiveEntry{name: `a\b`, body: "2"})
		}); !strings.Contains(message, "duplicate archive path") {
			t.Errorf("%s duplicate: %q", kind, message)
		}
	}
}
