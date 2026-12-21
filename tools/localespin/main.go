// Writes and checks the sdk's localizations LOCALES pin,
// testdata/localizations-locales-pin.txt: the languages the apps ship, as the
// localizations store's gen/store.mjs lists them (LOCALES) at one
// localizations commit, in its order, and that commit. The connection region
// order table is generated from the pin (tools/regionorder -locales) and
// TestConnectionRegionOrderTableCoversEveryShippedLanguage checks the table
// against it, never against a localizations checkout, so a localizations merge
// alone does not change the sdk suite's verdict (owner 2026-12-21). Moving the
// pin is a deliberate sdk commit (AUTHZ-CLIENT.md, "The localizations LOCALES
// pin").
//
// Run from the sdk repo:
//
//	go run ./tools/localespin update <localizations commit>  # pin the LOCALES at that commit
//	go run ./tools/localespin verify                         # the pin is exactly its commit's LOCALES
//	go run ./tools/localespin check [localizations ref]      # the LOCALES at ref (HEAD) against the pin
//
// After update, go generate ./... writes the table from the new pin (its
// go:generate is in connection_region_order.go); the table's test fails until
// it does. -localizations names the localizations repository
// (../localizations) and -pin the pin. The store is read with git alone, at a
// commit, never from the working tree, and nothing is fetched: a commit the
// repository does not hold cannot be read.
//
// Exit codes are those of tools/serverroutepin and tools/connectspecpin: check
// exits 0 when the LOCALES at the ref are the pinned ones in the pinned order,
// 1 when they differ, listing the languages added and removed or the new
// order, and 2 when it cannot tell. verify exits 0 when the pin is what update
// writes at its own commit, 1 when it is not, and 2 when it cannot tell.
// update exits 0 when it wrote the pin and 2 when it could not. Through go run
// any failure exits 1, and go prints the code; a script that needs it builds
// the tool.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// the store in the localizations repository
const storePath = "gen/store.mjs"

const pinHeader = `# The languages the apps ship: the LOCALES of the localizations store
# (gen/store.mjs) at the localizations commit below, in its order, one a line.
# The connection region order table is generated from this list
# (tools/regionorder -locales) and its test checks the table against it, never
# against a localizations checkout. Written by go run ./tools/localespin update
# <localizations commit>; do not edit by hand (AUTHZ-CLIENT.md, "The
# localizations LOCALES pin").
`

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// the store's LOCALES, and each quoted language in them
var localesPattern = regexp.MustCompile(`(?s)export const LOCALES = \[(.*?)\];`)
var quotedPattern = regexp.MustCompile(`"([^"]+)"`)

// failures that mean the answer is unknown, exit 2
type unknownError struct {
	err error
}

func (self unknownError) Error() string {
	return self.err.Error()
}

func unknown(format string, a ...any) error {
	return unknownError{err: fmt.Errorf(format, a...)}
}

func main() {
	flags := flag.NewFlagSet("localespin", flag.ContinueOnError)
	localizationsDir := flags.String("localizations", "../localizations", "the localizations repository")
	pinPath := flags.String("pin", "testdata/localizations-locales-pin.txt", "the pin")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "usage: go run ./tools/localespin [-localizations dir] [-pin file] update <localizations commit> | verify | check [localizations ref]\n")
		flags.PrintDefaults()
	}
	if err := flags.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	arguments := flags.Args()
	if len(arguments) == 0 {
		flags.Usage()
		os.Exit(2)
	}

	var err error
	switch command := arguments[0]; {
	case command == "update" && len(arguments) == 2:
		err = update(*localizationsDir, *pinPath, arguments[1])
	case command == "verify" && len(arguments) == 1:
		err = verify(*localizationsDir, *pinPath)
	case command == "check" && len(arguments) <= 2:
		ref := "HEAD"
		if len(arguments) == 2 {
			ref = arguments[1]
		}
		err = check(*localizationsDir, *pinPath, ref)
	default:
		flags.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.As(err, &unknownError{}) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func update(localizationsDir string, pinPath string, ref string) error {
	commit, locales, err := storeLocales(localizationsDir, ref)
	if err != nil {
		return err
	}
	if err := os.WriteFile(pinPath, renderPin(commit, locales), 0o644); err != nil {
		return unknown("write the pin: %w", err)
	}
	fmt.Printf("%s: pinned the %d LOCALES of localizations %s; now go generate ./... (connection_region_order.go), and commit the pin with the table\n", pinPath, len(locales), commit)
	return nil
}

func verify(localizationsDir string, pinPath string) error {
	raw, commit, _, err := readPin(pinPath)
	if err != nil {
		return err
	}
	_, locales, err := storeLocales(localizationsDir, commit)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, renderPin(commit, locales)) {
		return fmt.Errorf("%s is not the LOCALES of its localizations commit %s: run go run ./tools/localespin update %s", pinPath, commit, commit)
	}
	fmt.Printf("%s is the LOCALES of localizations %s\n", pinPath, commit)
	return nil
}

func check(localizationsDir string, pinPath string, ref string) error {
	_, pinCommit, pinned, err := readPin(pinPath)
	if err != nil {
		return err
	}
	commit, locales, err := storeLocales(localizationsDir, ref)
	if err != nil {
		return err
	}
	if slices.Equal(pinned, locales) {
		fmt.Printf("localizations at %s (%s) ships the LOCALES pinned at %s\n", ref, commit[:10], pinCommit[:10])
		return nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "localizations at %s (%s) ships LOCALES other than those pinned at %s, from the pin to localizations:\n", ref, commit[:10], pinCommit[:10])
	listed := false
	for _, locale := range locales {
		if !slices.Contains(pinned, locale) {
			fmt.Fprintf(&out, "  + %s\n", locale)
			listed = true
		}
	}
	for _, locale := range pinned {
		if !slices.Contains(locales, locale) {
			fmt.Fprintf(&out, "  - %s\n", locale)
			listed = true
		}
	}
	if !listed {
		// the order picks a base language's table when the store ships it
		// only with a region (tools/regionorder)
		fmt.Fprintf(&out, "  the same languages, in the order %s\n", strings.Join(locales, " "))
	}
	fmt.Fprintf(&out, "to move the pin: go run ./tools/localespin update %s, then go generate ./... (AUTHZ-CLIENT.md)", commit)
	return errors.New(out.String())
}

// The full commit that ref names in the localizations repository, and the
// store's LOCALES at that commit, in their order.
func storeLocales(localizationsDir string, ref string) (commit string, locales []string, err error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", nil, unknown("%q is not a localizations commit or ref", ref)
	}
	output, err := git(localizationsDir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", nil, unknown("the localizations repository %s holds no commit %q (this never fetches): %w", localizationsDir, ref, err)
	}
	commit = strings.TrimSpace(string(output))
	source, err := git(localizationsDir, "show", commit+":"+storePath)
	if err != nil {
		return "", nil, unknown("read %s at the localizations commit %s: %w", storePath, commit, err)
	}
	match := localesPattern.FindSubmatch(source)
	if match == nil {
		return "", nil, unknown("%s at the localizations commit %s names no LOCALES", storePath, commit)
	}
	for _, quoted := range quotedPattern.FindAllSubmatch(match[1], -1) {
		locales = append(locales, string(quoted[1]))
	}
	if len(locales) == 0 {
		return "", nil, unknown("%s at the localizations commit %s has empty LOCALES", storePath, commit)
	}
	return commit, locales, nil
}

// The output of a git command in dir, which reads only what the repository
// holds: no lazy fetch of a partial clone, no prompt and no optional lock in
// a shared checkout.
func git(dir string, arguments ...string) ([]byte, error) {
	command := exec.Command("git", append([]string{"-C", dir}, arguments...)...)
	command.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("%w: %s", err, message)
		}
		return nil, err
	}
	return output, nil
}

func renderPin(commit string, locales []string) []byte {
	var out bytes.Buffer
	out.WriteString(pinHeader)
	fmt.Fprintf(&out, "localizations %s\n", commit)
	for _, locale := range locales {
		out.WriteString(locale + "\n")
	}
	return out.Bytes()
}

// The pin's bytes, its commit and its languages, in their order.
func readPin(pinPath string) (raw []byte, commit string, locales []string, err error) {
	raw, err = os.ReadFile(pinPath)
	if err != nil {
		return nil, "", nil, unknown("read the pin: %w", err)
	}
	for i, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		switch value, isCommit := strings.CutPrefix(line, "localizations "); {
		case strings.HasPrefix(line, "#"):
		case isCommit:
			if commit != "" || !commitPattern.MatchString(value) {
				return nil, "", nil, unknown("%s:%d: want one line localizations <full commit>", pinPath, i+1)
			}
			commit = value
		case line == "" || strings.ContainsAny(line, " \t\"#"):
			return nil, "", nil, unknown("%s:%d: want a language, one a line", pinPath, i+1)
		default:
			locales = append(locales, line)
		}
	}
	if commit == "" || len(locales) == 0 {
		return nil, "", nil, unknown("%s pins no localizations commit or no language", pinPath)
	}
	return raw, commit, locales, nil
}
