package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A repository of one spec, and the commits of each version given.
func testSpecRepository(t *testing.T, specPath string, versions ...string) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	run := func(arguments ...string) string {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, arguments...)...)
		command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", arguments, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("init", "-q")
	path := filepath.Join(dir, specPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	commits := []string{}
	for _, version := range versions {
		if err := os.WriteFile(path, []byte(version), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", "-A")
		run("commit", "-q", "-m", "spec")
		commits = append(commits, run("rev-parse", "HEAD"))
	}
	return dir, commits
}

func testSpec(path string) string {
	return "openapi: 3.1.0\npaths:\n  " + path + ":\n    get:\n      operationId: read\n"
}

func TestThePinHoldsBothSpecs(t *testing.T) {
	connectDir, connectCommits := testSpecRepository(t, "api/bringyour.yml", testSpec("/account"), testSpec("/account")+"  /plan:\n    get: {}\n", testSpec("/sidecar"))
	sidecarDir, sidecarCommits := testSpecRepository(t, "api/sidecar.yml", testSpec("/sidecar"), testSpec("/sidecar")+"  /mail:\n    get: {}\n")
	sources := specSources(connectDir, sidecarDir)
	pinDir := t.TempDir()

	if err := update(sources, pinDir, []string{connectCommits[0], sidecarCommits[0]}); err != nil {
		t.Fatal(err)
	}
	if err := verify(sources, pinDir); err != nil {
		t.Errorf("verify after update: %v", err)
	}
	if err := check(sources, pinDir, []string{connectCommits[0], sidecarCommits[0]}); err != nil {
		t.Errorf("check at the pin: %v", err)
	}

	// a change in either repository is told, with the operation
	err := check(sources, pinDir, []string{connectCommits[1], sidecarCommits[1]})
	if err == nil || !strings.Contains(err.Error(), "+ GET /plan") || !strings.Contains(err.Error(), "+ GET /mail") {
		t.Errorf("check of two changed specs: %v", err)
	}
	if err := check(sources, pinDir, []string{connectCommits[0], sidecarCommits[1]}); err == nil || strings.Contains(err.Error(), "/plan") {
		t.Errorf("check of a changed sidecar spec alone: %v", err)
	}

	// a path in both specs is not pinned, and the pin stays as it was
	if err := update(sources, pinDir, []string{connectCommits[2], sidecarCommits[0]}); !errors.As(err, &unknownError{}) {
		t.Errorf("update of specs that share a path: %v", err)
	}
	if err := verify(sources, pinDir); err != nil {
		t.Errorf("verify after a refused update: %v", err)
	}

	// either copy edited by hand fails verify
	for _, source := range sources {
		path := filepath.Join(pinDir, source.copyFileName)
		copied, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(copied, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := verify(sources, pinDir); err == nil || errors.As(err, &unknownError{}) {
			t.Errorf("verify of an edited %s: %v", source.copyFileName, err)
		}
		if err := os.WriteFile(path, copied, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAPinWithoutASidecarCommitIsNotRead(t *testing.T) {
	pinDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pinDir, pinFileName), []byte("connect "+strings.Repeat("a", 40)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pinDir, "bringyour.yml"), []byte(testSpec("/account")), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readPin(specSources("connect", "sidecar"), pinDir); err == nil || !strings.Contains(err.Error(), "pins no sidecar commit") {
		t.Errorf("a pin of connect alone: %v", err)
	}
}
