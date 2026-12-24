// SPDX-License-Identifier: MPL-2.0
package main

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func nugetFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "URnetwork.1.2.3.nupkg")
	f, err := os.Create(p)
	must(err)
	z := zip.NewWriter(f)
	for name, body := range files {
		w, err := z.Create(name)
		must(err)
		_, err = w.Write([]byte(body))
		must(err)
	}
	must(z.Close())
	must(f.Close())
	return p
}

func TestNugetPackageHoldsItsLicenseAndNoBuildPath(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	must(err)
	good := map[string]string{"README.md": "r", "LICENSE": "l", "NOTICE": "n", "lib/net8.0/URnetwork.dll": "MZ /urnetwork/obj/URnetwork.pdb"}
	with := func(name, body string) map[string]string {
		m := map[string]string{name: body}
		for k, v := range good {
			if _, ok := m[k]; !ok {
				m[k] = v
			}
		}
		return m
	}
	noLicense := with("", "")
	delete(noLicense, "")
	delete(noLicense, "LICENSE")
	for name, test := range map[string]struct {
		files map[string]string
		want  string
	}{
		"complete":              {good, ""},
		"no license":            {noLicense, "has no LICENSE"},
		"build directory":       {with("lib/net8.0/URnetwork.dll", "MZ "+dir+"/obj/URnetwork.pdb"), "names its build directory"},
		"its resolved spelling": {with("lib/net8.0/URnetwork.dll", "MZ "+real+"/obj/URnetwork.pdb"), "names its build directory"},
	} {
		err := attempt(func() { checkNuget(nugetFixture(t, test.files), dir) })
		if (test.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCSharpPackagingDoesNotStartPersistentBuildServers(t *testing.T) {
	sourceRoot := root
	root = t.TempDir()
	t.Cleanup(func() { root = sourceRoot })
	t.Setenv("SDK_PACKAGE_VERSION", "1.2.3")
	copyFile(filepath.Join(sourceRoot, "csharp/global.json"), path("csharp/global.json"))
	textFile(path("csharp/URnetwork.csproj"), "<Project />\n")
	textFile(path("LICENSE"), "fixture license\n")
	textFile(path("NOTICE"), "fixture notice\n")

	bin := t.TempDir()
	executable := filepath.Join(bin, "dotnet")
	log := filepath.Join(bin, "commands")
	// The fixture models the persistent-server choice without creating a real
	// orphan. Exercise the actual pack/check paths, not a duplicate argument list.
	toolScript(t, executable, fmt.Sprintf(`
case "$1" in
  --version) printf '8.0.131\n'; exit 0 ;;
  --list-runtimes) printf 'Microsoft.NETCore.App 8.0.31 [%%s/shared/Microsoft.NETCore.App]\n' %s; exit 0 ;;
  --info) printf 'Host:\n  Architecture: %%s\n' %s; exit 0 ;;
esac
action="$1"
shift
case "$action" in
  pack|run)
    disabled=no
    for argument in "$@"; do
      if [ "$argument" = --disable-build-servers ]; then disabled=yes; fi
    done
    if [ "$disabled" != yes ]; then
      printf 'persistent build server would outlive %%s\n' "$action" >&2
      exit 97
    fi
    ;;
  new|add) ;;
  *) exit 94 ;;
esac
printf '%%s\n' "$action" >> %s
if [ "$action" = pack ]; then
  while [ "$#" -gt 0 ]; do
    if [ "$1" = -o ]; then
      shift
      cp %s "$1/URnetwork.1.2.3.nupkg"
      exit 0
    fi
    shift
  done
  exit 95
fi
`, toolQuote(bin), toolQuote(dotnetArch()), toolQuote(log), toolQuote(nugetFixture(t, map[string]string{"README.md": "r", "LICENSE": "l", "NOTICE": "n"}))))
	// A missing guard must fail deterministically for either compiler entry
	// point, even on machines where an existing Roslyn server masks the leak.
	for _, action := range []string{"pack", "run"} {
		cmd := exec.Command(executable, action)
		if output, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 97 {
			t.Fatalf("unguarded %s was not rejected: %v, %s", action, err, output)
		}
	}
	t.Setenv("SDK_DOTNET", executable)
	lib := path("fixture-native.so")
	textFile(lib, "fixture native library\n")
	m := nativeManifest{ABI: 1, Version: "1.2.3", Libraries: []library{{
		Platform: "linux-amd64", Path: lib, SHA256: hash(lib), MinimumOS: "glibc-2.31",
	}}}
	out := path("csharp/dist")
	buildPackage("csharp", m, out)
	checkPackage("csharp", out)
	if got := string(read(log)); got != "pack\nnew\nadd\nrun\n" {
		t.Fatalf("unexpected C# command sequence: %q", got)
	}
	verifiedFiles(out, "1.2.3", true)
}
