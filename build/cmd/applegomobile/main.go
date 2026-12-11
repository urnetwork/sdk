// Command applegomobile builds the pinned gomobile for the Apple SDK recipe.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const gomobilePackage = "golang.org/x/mobile/cmd/gomobile"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: applegomobile <output binary>")
		os.Exit(2)
	}
	if err := buildGomobile(os.Args[1]); err != nil {
		fmt.Fprintf(os.Stderr, "applegomobile: %v\n", err)
		os.Exit(1)
	}
}

func buildGomobile(output string) error {
	output, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	locate := exec.Command("go", "list", "-f", "{{.Module.Dir}}", gomobilePackage)
	locate.Stderr = os.Stderr
	directory, err := locate.Output()
	if err != nil {
		return fmt.Errorf("locate pinned gomobile: %w", err)
	}
	work, err := os.MkdirTemp("", "apple-gomobile-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if err := os.CopyFS(work, os.DirFS(strings.TrimSpace(string(directory)))); err != nil {
		return err
	}

	// Xcode removed bitcode support. gomobile still embeds a second copy of
	// the native binding as LLVM IR. Disable the flag in the private copy.
	path := filepath.Join(work, "cmd", "gomobile", "env.go")
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	flag := regexp.MustCompile(`(?m)^[[:blank:]]*cflags \+= " -fembed-bitcode"\n`)
	if err := os.WriteFile(path, flag.ReplaceAll(source, nil), 0o600); err != nil {
		return err
	}

	build := exec.Command("go", "build", "-trimpath", "-mod=readonly", "-o", output, "./cmd/gomobile")
	build.Dir = work
	build.Env = append(os.Environ(), "GOWORK=off")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	return build.Run()
}
