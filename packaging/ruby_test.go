// SPDX-License-Identifier: MPL-2.0
package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRubyFFIInstallArguments(t *testing.T) {
	for _, test := range []struct {
		system, arch, platform string
	}{
		{"darwin", "arm64", "arm64-darwin"},
		{"darwin", "amd64", "x86_64-darwin"},
		{"linux", "arm64", ""},
		{"linux", "amd64", ""},
		{"windows", "arm64", ""},
		{"windows", "amd64", ""},
	} {
		t.Run(test.system+"-"+test.arch, func(t *testing.T) {
			want := []string{"install", "ffi", "-v", "1.17.4", "--no-document"}
			if test.platform != "" {
				want = append(want, "--platform", test.platform)
			}
			if got := rubyFFIInstallArgs(test.system, test.arch); !slices.Equal(got, want) {
				t.Fatalf("FFI arguments = %q, want %q", got, want)
			}
		})
	}
	if failure := panicMessage(func() { rubyFFIInstallArgs("darwin", "unknown") }); !strings.Contains(failure, "unsupported Darwin Ruby consumer architecture") {
		t.Fatalf("unknown architecture did not fail closed: %q", failure)
	}
}

// gem install takes a platform gem only when the Ruby's own platform matches it.
// The installed RubyGems decides here, for the platform each Ruby reports.
func TestGemPlatformsAreTheOnesRubyReports(t *testing.T) {
	ruby, err := exec.LookPath("ruby")
	if err != nil {
		t.Skip("Ruby unavailable")
	}
	for platform, reported := range map[string]string{
		"darwin-amd64":  "x86_64-darwin24",
		"darwin-arm64":  "arm64-darwin24",
		"linux-amd64":   "x86_64-linux",
		"linux-arm64":   "aarch64-linux",
		"windows-amd64": "x64-mingw-ucrt",
		"windows-arm64": "aarch64-mingw-ucrt",
	} {
		const script = `exit(Gem::Platform.new(ARGV[0]) === Gem::Platform.new(ARGV[1]))`
		if err := exec.Command(ruby, "-e", script, gemPlatform(platform), reported).Run(); err != nil {
			t.Errorf("a Ruby on %s does not take the gem %s", reported, gemPlatform(platform))
		}
	}
	if panicMessage(func() { gemPlatform("linux-riscv64") }) == "" {
		t.Error("accepted a platform without a name")
	}
}

func TestRubyFFIExplicitPlatformRejectsOtherDarwinArchitecture(t *testing.T) {
	ruby, err := exec.LookPath("ruby")
	if err != nil {
		t.Skip("Ruby unavailable; fake-CLI and platform argument regressions remain mandatory")
	}
	for _, test := range []struct{ arch, wanted, rejected string }{
		{"arm64", "arm64-darwin", "x86_64-darwin"},
		{"amd64", "x86_64-darwin", "arm64-darwin"},
	} {
		t.Run(test.arch, func(t *testing.T) {
			// Offline reproduction of Apple's universal-platform ambiguity using
			// the real RubyGems option parser. Never run the install command.
			// RubyGems 4 removed Gem::Platform.match (deprecated since 3.3); the
			// installer asks match_gem? for a named gem, which older RubyGems lack.
			const script = `
match = if Gem::Platform.respond_to?(:match_gem?)
  ->(platform) { Gem::Platform.match_gem?(platform, "ffi") }
else
  Gem::Platform.method(:match)
end
wanted, rejected = ARGV.shift(2).map { |value| Gem::Platform.new(value) }
Gem::Platform.instance_variable_set(:@local, Gem::Platform.new("universal-darwin-25"))
Gem.platforms = [Gem::Platform::RUBY, Gem::Platform.local]
abort "fixture did not reproduce universal ambiguity" unless match.(wanted) && match.(rejected)
Gem::Commands::InstallCommand.new.handle_options(ARGV)
abort "wrong CPU remains installable" if match.(rejected)
abort "correct CPU is not installable" unless match.(wanted)
`
			args := []string{"-rrubygems/commands/install_command", "-e", script, "--", test.wanted, test.rejected}
			args = append(args, rubyFFIInstallArgs("darwin", test.arch)[1:]...)
			cmd := exec.Command(ruby, args...)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("RubyGems platform selection: %v\n%s", err, output)
			}
		})
	}
}

func TestRubyPackageCheckPinsHostFFIPlatform(t *testing.T) {
	out, artifact := fixturePackage(t, "urnetwork.fixture.gem")
	bin := t.TempDir()
	log := filepath.Join(bin, "commands")
	ffiCommand := "install ffi -v 1.17.4 --no-document"
	if runtime.GOOS == "darwin" {
		switch runtime.GOARCH {
		case "arm64":
			ffiCommand += " --platform arm64-darwin"
		case "amd64":
			ffiCommand += " --platform x86_64-darwin"
		default:
			t.Fatalf("unsupported Darwin test architecture %s", runtime.GOARCH)
		}
	}
	// Model a universal RubyGems resolver that can select the wrong binary
	// unless its caller restricts Darwin dependencies to the native SDK's CPU.
	toolScript(t, filepath.Join(bin, "gem"), fmt.Sprintf(`
[ "$GEM_HOME" = "$GEM_PATH" ] || exit 91
case "$GEM_HOME" in */urnetwork-package-check-*/gems) ;; *) exit 92 ;; esac
case "$*" in
  %s) printf 'ffi\n' >> %s ;;
  %s) printf 'sdk\n' >> %s ;;
  *) printf 'unexpected gem arguments: %%s\n' "$*" >&2; exit 97 ;;
esac
`, toolQuote(ffiCommand), toolQuote(log), toolQuote("install --local --ignore-dependencies --no-document "+artifact), toolQuote(log)))
	toolScript(t, filepath.Join(bin, "ruby"), fmt.Sprintf(`
[ "$1" = -e ] && { printf 3.0.0; exit; }
[ "$1" = %s ] || exit 93
[ "$GEM_HOME" = "$GEM_PATH" ] || exit 94
[ "$SDK_GEM_VERSION" = '2026.9.14.pre.123' ] || exit 95
printf 'consumer\n' >> %s
`, toolQuote(path("packaging/smoke_ruby.rb")), toolQuote(log)))
	t.Setenv("PATH", bin)
	t.Setenv("GEM_HOME", "/not-the-consumer-gems")
	t.Setenv("GEM_PATH", "/not-the-consumer-gems")
	checkPackage("ruby", out)
	if got := string(read(log)); got != "ffi\nsdk\nconsumer\n" {
		t.Fatalf("unexpected Ruby command sequence: %q", got)
	}
	verifiedFiles(out, "2026.9.14-123", true)
}

// macOS has a Ruby 2.6, too old for the ready-made ffi gem, and Homebrew keeps
// its newer one out of PATH. The check takes that one, with its own gem program.
func TestRubyPackageCheckPassesOverAnOldRuby(t *testing.T) {
	out, _ := fixturePackage(t, "urnetwork.fixture.gem")
	old, homebrew := t.TempDir(), t.TempDir()
	log := filepath.Join(old, "commands")
	for directory, version := range map[string]string{old: "2.6.10", filepath.Join(homebrew, "bin"): "4.0.9"} {
		toolScript(t, filepath.Join(directory, "ruby"), fmt.Sprintf(`
[ "$1" = -e ] && { printf %s; exit; }
printf 'ruby %s\n' >> %s
`, version, version, toolQuote(log)))
		toolScript(t, filepath.Join(directory, "gem"), fmt.Sprintf(`
printf 'gem %s\n' >> %s
`, version, toolQuote(log)))
	}
	toolScript(t, filepath.Join(old, "brew"), fmt.Sprintf(`
[ "$*" = '--prefix ruby' ] && printf '%%s\n' %s
`, toolQuote(homebrew)))
	t.Setenv("PATH", old)
	checkPackage("ruby", out)
	if got, want := string(read(log)), "gem 4.0.9\ngem 4.0.9\nruby 4.0.9\n"; got != want {
		t.Fatalf("Ruby runs %q, want %q", got, want)
	}

	_, _, err := findRuby([]string{filepath.Join(old, "ruby"), filepath.Join(old, "absent")})
	if err == nil || !strings.Contains(err.Error(), "brew install ruby") || !strings.Contains(err.Error(), `"2.6.10"`) {
		t.Fatalf("an old Ruby alone: %v", err)
	}
}
