package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A reader copies the version from the README of the Swift package's repository.
func TestSwiftReadmeShowsThePackagesVersion(t *testing.T) {
	sourceRoot := root
	fixture := t.TempDir()
	for _, name := range []string{"LICENSE", "NOTICE"} {
		copyFile(legalPath(name), filepath.Join(fixture, name))
	}
	copyFile(path("swift/README.md"), filepath.Join(fixture, "swift/README.md"))
	framework := filepath.Join(fixture, "URnetworkSdk.xcframework.zip")
	textFile(framework, "framework")
	root = fixture
	t.Cleanup(func() { root = sourceRoot })
	t.Setenv("SDK_PACKAGE_VERSION", "2026.12.22")
	t.Setenv("SDK_XCFRAMEWORK_ZIP", framework)
	packageMobile("swift")
	readme := string(read(path("swift/dist/artifacts/README.md")))
	if !strings.Contains(readme, `.package(url: "https://github.com/urnetwork/sdk-swift", from: "2026.12.22")`) || strings.Contains(readme, "0.0.1-dev.0") {
		t.Fatalf("the README does not show version 2026.12.22:\n%s", readme)
	}
}

func TestXCFrameworkVersionedLinks(t *testing.T) {
	for _, target := range []string{"Versions/Current/Headers", "../../../../outside", "/tmp/outside"} {
		t.Run(target, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "sdk.zip")
			f, err := os.Create(archive)
			must(err)
			z := zip.NewWriter(f)
			root := "URnetworkSdk.xcframework/macos-arm64/URnetworkSdk.framework/"
			w, err := z.Create(root + "Versions/A/Headers/Sdk.objc.h")
			must(err)
			_, err = w.Write([]byte("- (SdkSocket*)openSocket:(NSString*)network;"))
			must(err)
			h := &zip.FileHeader{Name: root + "Headers"}
			h.SetMode(os.ModeSymlink | 0755)
			w, err = z.CreateHeader(h)
			must(err)
			_, err = w.Write([]byte(target))
			must(err)
			must(z.Close())
			must(f.Close())
			valid := target == "Versions/Current/Headers"
			defer func() {
				if rejected := recover() != nil; rejected == valid {
					t.Fatalf("target %q: rejected=%v, want %v", target, rejected, !valid)
				}
			}()
			validateXCFramework(archive)
		})
	}
}
