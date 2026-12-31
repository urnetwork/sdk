package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// An exception a callback throws on a thread of Go's does not reach the next
// callback on it. The binding is the one the installed gobind writes for
// testdata/callbacks, built for this host with a stand-in for ART that keeps
// its rule for a pending exception (testdata/harness). Without the fix the
// second callback's lookup answers null and the process aborts with "Unknown
// reference", as in the reports (go_seq_from_refnum).
func TestCallbackExceptionDoesNotReachTheNextCallback(t *testing.T) {
	output, err := runTestBinding(t, writeTestBinding(t), "go")
	if err != nil {
		t.Fatalf("the callback after one that threw ended the process: %v\n%s", err, output)
	}
	if !strings.Contains(output, "the second callback ran 1 times, exception pending 0\n") {
		t.Fatalf("the callback after one that threw did not run:\n%s", output)
	}
	// the exception is not lost: its stack is in logcat and in the sdk's log
	for _, want := range []string{
		"logcat 6 go/Seq: a callback threw: java.lang.IllegalStateException: thrown by the test\n",
		"sdk log: a callback threw: java.lang.IllegalStateException: thrown by the test\n",
	} {
		if strings.Count(output, want) != 1 {
			t.Errorf("%q is not in the output once:\n%s", want, output)
		}
	}
}

// On a thread of Java's the exception stays pending, so Java's own call into Go
// throws it.
func TestCallbackExceptionOnAJavaThreadReachesItsCaller(t *testing.T) {
	output, err := runTestBinding(t, writeTestBinding(t), "java")
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if output != "exception pending 1\n" {
		t.Fatalf("the exception did not stay for Java's caller, or was logged:\n%s", output)
	}
}

// A gobind whose c code the fix does not know fails the build.
func TestChangedGobindFailsTheBuild(t *testing.T) {
	outDir := writeTestBinding(t)
	// the fixed code is a changed one
	if err := fixAndroidBinding(outDir, glogModulePath); err == nil || !strings.Contains(err.Error(), "gobind has changed") {
		t.Fatalf("fixing changed code answered %v, want a refusal", err)
	}
}

// An Apple binding has no such code and is left as gobind wrote it.
func TestOtherBindingsAreLeftAsGobindWroteThem(t *testing.T) {
	outDir := t.TempDir()
	bin := buildTestGobind(t)
	command := exec.Command(filepath.Join(bin, "fixed", "gobind"), "-lang=go,objc", "-outdir="+outDir, testBindingPackage)
	command.Dir = testBuildDir(t)
	command.Env = testGobindEnv(bin, "ios")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(outDir, "src", "gobind", "callback_exception_android.go")); !os.IsNotExist(err) {
		t.Fatalf("an apple binding was fixed: %v", err)
	}
}

const testBindingPackage = "github.com/urnetwork/sdk/v2026/build/cmd/gobind/testdata/callbacks"

// The sdk's build module, whose gobind is the one the build installs.
func testBuildDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// Builds the installed gobind and this program, in directories of their own.
func buildTestGobind(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	for _, program := range []struct {
		dir string
		pkg string
	}{
		{"installed", "golang.org/x/mobile/cmd/gobind"},
		{"fixed", "./cmd/gobind"},
	} {
		command := exec.Command("go", "build", "-o", filepath.Join(bin, program.dir, "gobind"), program.pkg)
		command.Dir = testBuildDir(t)
		command.Env = append(os.Environ(), "GOWORK=off")
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", program.pkg, err, output)
		}
	}
	return bin
}

// The environment gomobile runs gobind in, with this program first on PATH.
func testGobindEnv(bin string, goos string) []string {
	return append(os.Environ(),
		"GOWORK=off", "GOOS="+goos, "CGO_ENABLED=1",
		"PATH="+filepath.Join(bin, "fixed")+":"+filepath.Join(bin, "installed")+":"+os.Getenv("PATH"),
	)
}

// Writes the binding of testdata/callbacks as a build does, and returns its
// directory.
func writeTestBinding(t *testing.T) string {
	t.Helper()
	outDir := t.TempDir()
	bin := buildTestGobind(t)
	command := exec.Command(filepath.Join(bin, "fixed", "gobind"), "-lang=go,java", "-outdir="+outDir, testBindingPackage)
	command.Dir = testBuildDir(t)
	command.Env = testGobindEnv(bin, "android")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	return outDir
}

// Builds the binding's c code for this host with the harness and runs it with
// the calls on the named thread.
func runTestBinding(t *testing.T, outDir string, thread string) (string, error) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the harness is built on the build hosts, darwin and linux")
	}
	harness, err := filepath.Abs(filepath.Join("testdata", "harness"))
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "harness")
	source := filepath.Join(outDir, "src", "gobind")
	command := exec.Command("cc", "-D__GOBIND_ANDROID__", "-D_GNU_SOURCE", "-pthread",
		"-I", harness, "-I", source, "-o", program,
		filepath.Join(source, "seq_android.c"),
		filepath.Join(source, "callbacks_android.c"),
		filepath.Join(harness, "harness.c"),
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build the harness: %v\n%s", err, output)
	}
	output, err := exec.Command(program, thread).CombinedOutput()
	return string(output), err
}
