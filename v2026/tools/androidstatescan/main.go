// Fails android's build when the app keeps a value in state that the sdk
// binding's equals cannot tell from the one before (internal/bindingscan;
// CODESTYLE, SDK). Android's build.sh and the nightly (build/all/run.sh) run it
// from the sdk:
//
//	go -C ../sdk run ./tools/androidstatescan <android>/app/app/src <android>/binding-state-allowed.txt
//
// A state holder (Compose's mutableStateOf with its default policy, Kotlin's
// state flows) keeps the value it holds when the next one is equal to it, so a
// value whose equals is blind (a list, a type with no exported field, or a
// value that holds one, unless the type has its Version) keeps drawing the
// value before. Each such holder takes a policy of its own
// (referentialEqualityPolicy) or a value of the app's that compares what it
// shows, or is named in the allowlist with the reason its blind part never
// changes alone there. The android repo keeps the allowlist, so a change of
// the app and of its list land together.
//
// The allowlist names each holder on a line of its own as
// "<path from the source root>|<type as written>", the key the scan prints,
// and gives its reason on the indented lines that follow. Blank lines and lines
// that start with # are comments.
//
// The binding types are the sdk's in the working directory, which go -C makes
// the sdk checkout, or in -sdk. Relative paths are from the working directory.
//
// Exit status: 0 when every holder found is allowed and every allowlist entry
// names one; 1 when a holder is not allowed or an entry names none any more,
// each named on a line of its own; 2 when the sdk, the sources or the
// allowlist cannot be read. go run exits 1 for any failure of the program and
// prints its status ("exit status 2").
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/urnetwork/sdk/v2026/internal/bindingscan"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// The exit status of a scan with the arguments: the verdict goes to stdout
// when clean, and each problem to stderr.
func run(args []string, stdout io.Writer, stderr io.Writer) int {
	flags := flag.NewFlagSet("androidstatescan", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sdkDirectory := flags.String("sdk", ".", "the sdk checkout whose binding types are read")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: androidstatescan [-sdk <sdk>] <android source root> <allowlist>")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 2 {
		flags.Usage()
		return 2
	}
	sourceRoot := flags.Arg(0)
	allowlistPath := flags.Arg(1)
	cannotRead := func(err error) int {
		fmt.Fprintf(stderr, "androidstatescan: %v\n", err)
		return 2
	}

	if err := checkSdk(*sdkDirectory); err != nil {
		return cannotRead(err)
	}
	allowed, err := readAllowlist(allowlistPath)
	if err != nil {
		return cannotRead(err)
	}
	types, err := bindingscan.ReadTypes(*sdkDirectory)
	if err != nil {
		return cannotRead(err)
	}
	findings, err := bindingscan.AndroidBlindState(types, sourceRoot)
	if err != nil {
		return cannotRead(err)
	}

	notAllowed := []string{}
	allowedSeen := map[string]bool{}
	for _, finding := range findings {
		if _, ok := allowed[finding.Key]; ok {
			allowedSeen[finding.Key] = true
			continue
		}
		notAllowed = append(notAllowed, finding.String())
	}
	stale := []string{}
	for key := range allowed {
		if !allowedSeen[key] {
			stale = append(stale, key)
		}
	}
	slices.Sort(notAllowed)
	slices.Sort(stale)
	for _, finding := range notAllowed {
		fmt.Fprintf(stderr, "not allowed: %s\n", finding)
	}
	for _, key := range stale {
		fmt.Fprintf(stderr, "stale: %s\n", key)
	}
	if len(notAllowed) > 0 || len(stale) > 0 {
		fmt.Fprintf(stderr, ""+
			"androidstatescan: %d not allowed, %d stale (allowlist %s). "+
			"A holder of a value the sdk binding's equals cannot tell apart takes a policy of its own (referentialEqualityPolicy) "+
			"or a value of the app's that compares what it shows; one whose blind part never changes alone goes in the allowlist "+
			"with its reason; a stale entry, which no holder needs any more, leaves it.\n",
			len(notAllowed), len(stale), allowlistPath)
		return 1
	}
	fmt.Fprintf(stdout, "androidstatescan: %d holders found, %d allowed, none other\n", len(findings), len(allowedSeen))
	return 0
}

var goModModule = regexp.MustCompile(`(?m)^module\s+(\S+)\s*$`)

// An error unless the directory is the sdk's root module, so a wrong path is
// not a scan against no binding types that passes.
func checkSdk(directory string) error {
	goMod, err := os.ReadFile(filepath.Join(directory, "go.mod"))
	if err != nil {
		return fmt.Errorf("the sdk checkout: %w", err)
	}
	match := goModModule.FindSubmatch(goMod)
	if match == nil || string(match[1]) != "github.com/urnetwork/sdk/v2026" {
		return fmt.Errorf("%s is not the sdk's root module", directory)
	}
	return nil
}

// Each allowlist entry's key, with its reason.
func readAllowlist(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	allowed := map[string]string{}
	keys := []string{}
	key := ""
	lineNumber := 0
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		lineNumber += 1
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case line[0] == ' ' || line[0] == '\t':
			if key == "" {
				return nil, fmt.Errorf("%s:%d: a reason with no entry before it", path, lineNumber)
			}
			allowed[key] = strings.TrimSpace(allowed[key] + " " + trimmed)
		default:
			if !strings.Contains(trimmed, "|") {
				return nil, fmt.Errorf("%s:%d: an entry is \"<path>|<type>\": %s", path, lineNumber, trimmed)
			}
			if _, ok := allowed[trimmed]; ok {
				return nil, fmt.Errorf("%s:%d: %s is listed twice", path, lineNumber, trimmed)
			}
			key = trimmed
			keys = append(keys, key)
			allowed[key] = ""
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	missing := []error{}
	for _, key := range keys {
		if allowed[key] == "" {
			missing = append(missing, fmt.Errorf("%s: %s has no reason", path, key))
		}
	}
	if err := errors.Join(missing...); err != nil {
		return nil, err
	}
	return allowed, nil
}
