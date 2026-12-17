// Command gobind runs the installed gobind with its own arguments, then fixes
// the Android binding it wrote: a Java exception that a callback throws no
// longer stays pending on the Go thread that called it.
//
// gobind ends a call from Go into Java without looking for an exception, unless
// the method returns an error. On a thread of Java's the exception is thrown
// when Java's own call into Go returns. A thread of Go's has no such caller, so
// the exception waited there for whatever that thread called next, and that
// call, of an unrelated callback, aborted the process: its lookup answered null
// ("Unknown reference", go_seq_from_refnum), or ART met the exception as it
// loaded a class ("No pending exception expected"). Play Android vitals, 60 days
// to 2026-12-03: crashes in go_seq_from_refnum, in the callbacks' cproxysdk
// functions and at the first lines of the callbacks themselves.
//
// A call into Java on a thread of Go's now ends by logging the exception and
// clearing it, as the C++ wrapper the desktop apps use does with a callback's
// exception. The exception's stack goes to logcat and to the sdk's log.
//
// gomobile runs the first gobind on PATH, so the build puts this one first
// (Makefile, build_android).
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The c code that takes the exception, put before the binding's first use of it.
//
//go:embed callback_exception.c.txt
var callbackExceptionC string

// The Go side of it, which writes the exception to the sdk's log. Added to the
// generated package, whose c code calls it, with its glog import set to the
// glog the bound packages link (glogImportPlaceholder, linkedGlogImportPath).
//
//go:embed callback_exception_android.go.txt
var callbackExceptionGo string

// Where callbackExceptionGo's glog import path goes.
const glogImportPlaceholder = "GLOG_IMPORT_PATH"

// The glog module's path without a major version. Written in two parts so that
// the release's rewrite of urnetwork import paths in Go sources (build
// all/run.sh, go_edit_require), which matches the whole quoted path, leaves it
// as it is: the path names the module under either layout.
const glogModulePath = "github.com/urnetwork/" + "glog"

// The places of the generated c code that end a call into Java. Each must be
// there exactly once, so a gobind that changes them fails the build rather than
// ship the binding unfixed.
var bindingEdits = []struct {
	old string
	new string
}{
	{
		old: `// Pop the current local frame, freeing all JNI local references in it
void go_seq_pop_local_frame(JNIEnv *env) {
	(*env)->PopLocalFrame(env, NULL);
}
`,
		new: callbackExceptionC + `
// Pop the current local frame, freeing all JNI local references in it
void go_seq_pop_local_frame(JNIEnv *env) {
	go_seq_take_callback_exception(env);
	(*env)->PopLocalFrame(env, NULL);
}
`,
	},
	{
		old: `	(*env)->CallStaticVoidMethod(env, seq_class, seq_incRefnum, (jint)ref);
}
`,
		new: `	(*env)->CallStaticVoidMethod(env, seq_class, seq_incRefnum, (jint)ref);
	go_seq_take_callback_exception(env);
}
`,
	},
	{
		old: `	(*env)->CallStaticVoidMethod(env, seq_class, seq_decRef, (jint)ref);
}
`,
		new: `	(*env)->CallStaticVoidMethod(env, seq_class, seq_decRef, (jint)ref);
	go_seq_take_callback_exception(env);
}
`,
	},
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "gobind: %v\n", err)
		os.Exit(1)
	}
}

// Runs the installed gobind, then fixes the Android binding when it wrote one.
func run(args []string) error {
	gobind, err := findInstalledGobind()
	if err != nil {
		return err
	}
	command := exec.Command(gobind, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		return err
	}
	if !strings.Contains(","+flagValue(args, "lang")+",", ",java,") {
		return nil
	}
	outDir := flagValue(args, "outdir")
	if outDir == "" {
		return errors.New("a java binding without -outdir cannot be fixed")
	}
	glogImportPath, err := linkedGlogImportPath(flagValue(args, "tags"), packageArgs(args))
	if err != nil {
		return err
	}
	return fixAndroidBinding(outDir, glogImportPath)
}

// The packages to bind: the arguments that are not flags. gomobile passes every
// flag as -name=value.
func packageArgs(args []string) []string {
	packages := []string{}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			packages = append(packages, arg)
		}
	}
	return packages
}

// The import path of the glog the bound packages link, which the binding's
// callback log must import too. A release build moves every urnetwork module to
// a major version path (/vNNNN) and rewrites the imports of its Go sources, but
// not of callbackExceptionGo, so a path written here would be the unversioned
// one in a release: the binding then linked two glogs, each registering the same
// flags as it loads, and the library panicked before any app code ran ("flag
// redefined: log_dir"; every android build from 2026.12.5). Two glogs in the
// bound packages fail the build for the same reason. Without one there, the
// glog of the build's module graph. Runs go list in gobind's environment and
// directory, which gomobile sets for the binding.
func linkedGlogImportPath(tags string, packages []string) (string, error) {
	listArgs := []string{"list", "-deps", "-f", "{{.ImportPath}}"}
	if tags != "" {
		listArgs = append(listArgs, "-tags="+tags)
	}
	listArgs = append(listArgs, packages...)
	importPaths, err := goList(listArgs...)
	if err != nil {
		return "", fmt.Errorf("list the bound packages' dependencies: %w", err)
	}
	glogImportPath, found, err := oneGlog(importPaths, "the bound packages link")
	if err != nil || found {
		return glogImportPath, err
	}
	modulePaths, err := goList("list", "-m", "-f", "{{.Path}}", "all")
	if err != nil {
		return "", fmt.Errorf("list the build's modules: %w", err)
	}
	glogImportPath, found, err = oneGlog(modulePaths, "the build's module graph has")
	if err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("neither the bound packages nor the build's module graph have a glog for the binding's callback log")
	}
	return glogImportPath, nil
}

// Runs the go command and returns the lines it printed.
func goList(args ...string) ([]string, error) {
	command := exec.Command("go", args...)
	command.Stderr = os.Stderr
	output, err := command.Output()
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(output)), nil
}

// The one glog package or module among paths, and whether there is one; an
// error when there are more.
func oneGlog(paths []string, where string) (string, bool, error) {
	glogs := []string{}
	for _, path := range paths {
		if isGlogPath(path) {
			glogs = append(glogs, path)
		}
	}
	switch len(glogs) {
	case 0:
		return "", false, nil
	case 1:
		return glogs[0], true, nil
	default:
		return "", false, fmt.Errorf("%s %d glogs (%s): a binary with more than one panics as it loads (flag redefined: log_dir)", where, len(glogs), strings.Join(glogs, ", "))
	}
}

// Whether path is the glog module's root package, under its path without a
// major version or with one (/vN).
func isGlogPath(path string) bool {
	rest, ok := strings.CutPrefix(path, glogModulePath)
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	digits, ok := strings.CutPrefix(rest, "/v")
	if !ok || digits == "" {
		return false
	}
	for _, digit := range digits {
		if digit < '0' || '9' < digit {
			return false
		}
	}
	return true
}

// callbackExceptionGo with its glog import set to glogImportPath.
func callbackExceptionGoFor(glogImportPath string) (string, error) {
	if count := strings.Count(callbackExceptionGo, glogImportPlaceholder); count != 1 {
		return "", fmt.Errorf("callback_exception_android.go.txt: %d glog import placeholders, want 1", count)
	}
	return strings.Replace(callbackExceptionGo, glogImportPlaceholder, glogImportPath, 1), nil
}

// The first gobind on PATH that is not this program.
func findInstalledGobind() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	selfInfo, err := os.Stat(self)
	if err != nil {
		return "", err
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		path := filepath.Join(dir, "gobind")
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 || os.SameFile(info, selfInfo) {
			continue
		}
		return path, nil
	}
	return "", errors.New("the installed gobind is not on PATH (make init_tools)")
}

// The value of -name=value or -name value, "" without one.
func flagValue(args []string, name string) string {
	for i, arg := range args {
		arg = strings.TrimPrefix(arg, "-")
		arg = strings.TrimPrefix(arg, "-")
		if value, ok := strings.CutPrefix(arg, name+"="); ok {
			return value
		}
		if arg == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// Fixes the binding gobind wrote to outDir. Its callback log imports
// glogImportPath (linkedGlogImportPath).
func fixAndroidBinding(outDir string, glogImportPath string) error {
	callbackGo, err := callbackExceptionGoFor(glogImportPath)
	if err != nil {
		return err
	}
	bindingDir := filepath.Join(outDir, "src", "gobind")
	path := filepath.Join(bindingDir, "seq_android.c")
	sourceBytes, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	source := string(sourceBytes)
	for _, edit := range bindingEdits {
		if count := strings.Count(source, edit.old); count != 1 {
			return fmt.Errorf("%s: %d places to fix, want 1: gobind has changed\n%s", path, count, edit.old)
		}
		source = strings.Replace(source, edit.old, edit.new, 1)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(bindingDir, "callback_exception_android.go"), []byte(callbackGo), 0o644)
}
