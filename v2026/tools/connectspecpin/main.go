// Writes and checks the sdk's connect spec pin, js/connect-spec-pin: a copy of
// connect's api/bringyour.yml at one connect commit, byte for byte, and that
// commit. The js client is generated from the copy and checked against it
// (js/Makefile generate_openapi, check_openapi), never against a connect
// checkout, so a connect merge alone does not change the sdk suite's verdict
// (owner 2026-12-21). Moving the pin is a deliberate sdk commit
// (AUTHZ-CLIENT.md, "The connect spec pin").
//
// Run from the sdk repo:
//
//	go run ./tools/connectspecpin update <connect commit>  # pin the spec at that commit
//	go run ./tools/connectspecpin verify                   # the copy is exactly its commit's spec
//	go run ./tools/connectspecpin check [connect ref]      # the spec at ref (HEAD) against the pin
//
// After update, make -C js generate_openapi writes the client from the new
// copy; check_openapi fails until it does. -connect names the connect
// repository (../connect) and -pin the pin's directory (js/connect-spec-pin).
// The spec is read with git alone, at a commit, never from connect's working
// tree, and nothing is fetched: a commit the repository does not hold cannot
// be read.
//
// Exit codes are those of tools/serverroutepin and the server's nightly lock
// check: check exits 0 when the spec at the ref is the pinned copy, 1 when it
// differs, listing the operations, schemas and other parts that differ, and 2
// when it cannot tell. verify exits 0 when the copy is its commit's spec byte
// for byte, 1 when it is not, and 2 when it cannot tell. update exits 0 when it
// wrote the pin and 2 when it could not. Through go run any failure exits 1,
// and go prints the code; a script that needs it builds the tool.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// the spec in connect, and the pin's two files
const (
	specPath     = "api/bringyour.yml"
	copyFileName = "bringyour.yml"
	pinFileName  = "pin.txt"
)

const pinHeader = `# The connect commit whose api/bringyour.yml is bringyour.yml beside this
# file, byte for byte. The sdk's js client is generated from that copy and
# checked against it (js/Makefile generate_openapi, check_openapi), never
# against a connect checkout. Written by go run ./tools/connectspecpin update
# <connect commit>; do not edit either file by hand (AUTHZ-CLIENT.md, "The
# connect spec pin").
`

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// an operation's http methods, as OpenAPI names them in a path item
var operationMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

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
	flags := flag.NewFlagSet("connectspecpin", flag.ContinueOnError)
	connectDir := flags.String("connect", "../connect", "the connect repository")
	pinDir := flags.String("pin", "js/connect-spec-pin", "the pin's directory")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "usage: go run ./tools/connectspecpin [-connect dir] [-pin dir] update <connect commit> | verify | check [connect ref]\n")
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
		err = update(*connectDir, *pinDir, arguments[1])
	case command == "verify" && len(arguments) == 1:
		err = verify(*connectDir, *pinDir)
	case command == "check" && len(arguments) <= 2:
		ref := "HEAD"
		if len(arguments) == 2 {
			ref = arguments[1]
		}
		err = check(*connectDir, *pinDir, ref)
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

func update(connectDir string, pinDir string, ref string) error {
	commit, spec, err := connectSpec(connectDir, ref)
	if err != nil {
		return err
	}
	if _, err := parseSpec(spec); err != nil {
		return unknown("%s at the connect commit %s: %w", specPath, commit, err)
	}
	if err := os.WriteFile(filepath.Join(pinDir, copyFileName), spec, 0o644); err != nil {
		return unknown("write the pinned spec: %w", err)
	}
	if err := os.WriteFile(filepath.Join(pinDir, pinFileName), []byte(fmt.Sprintf("%sconnect %s\n", pinHeader, commit)), 0o644); err != nil {
		return unknown("write the pin: %w", err)
	}
	fmt.Printf("%s: pinned connect's spec at %s; now make -C js generate_openapi, and commit the pin with the client\n", pinDir, commit)
	return nil
}

func verify(connectDir string, pinDir string) error {
	commit, pinned, err := readPin(pinDir)
	if err != nil {
		return err
	}
	_, spec, err := connectSpec(connectDir, commit)
	if err != nil {
		return err
	}
	if !bytes.Equal(pinned, spec) {
		return fmt.Errorf("%s is not connect's %s at its commit %s: run go run ./tools/connectspecpin update %s", filepath.Join(pinDir, copyFileName), specPath, commit, commit)
	}
	fmt.Printf("%s is connect's %s at %s\n", filepath.Join(pinDir, copyFileName), specPath, commit)
	return nil
}

func check(connectDir string, pinDir string, ref string) error {
	pinCommit, pinned, err := readPin(pinDir)
	if err != nil {
		return err
	}
	commit, spec, err := connectSpec(connectDir, ref)
	if err != nil {
		return err
	}
	if bytes.Equal(pinned, spec) {
		fmt.Printf("connect at %s (%s) has the spec pinned at %s\n", ref, commit[:10], pinCommit[:10])
		return nil
	}
	pinnedSpec, err := parseSpec(pinned)
	if err != nil {
		return unknown("the pinned spec: %w", err)
	}
	refSpec, err := parseSpec(spec)
	if err != nil {
		return unknown("%s at the connect commit %s: %w", specPath, commit, err)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "connect at %s (%s) has a spec other than the one pinned at %s, from the pin to connect:\n", ref, commit[:10], pinCommit[:10])
	listed := false
	for _, section := range []struct {
		name  string
		lines []string
	}{
		{"operations", partDifferences(pinnedSpec.operations, refSpec.operations)},
		{"component schemas", partDifferences(pinnedSpec.schemas, refSpec.schemas)},
		{"other parts", partDifferences(pinnedSpec.others, refSpec.others)},
	} {
		if 0 < len(section.lines) {
			listed = true
			fmt.Fprintf(&out, "%d %s:\n", len(section.lines), section.name)
			for _, line := range section.lines {
				fmt.Fprintf(&out, "  %s\n", line)
			}
		}
	}
	if !listed {
		// the generated client still records the spec's hash, so it changes too
		fmt.Fprintf(&out, "no operation, schema or other part differs: only comments, layout or the order of parts\n")
	}
	fmt.Fprintf(&out, "to move the pin: go run ./tools/connectspecpin update %s, then make -C js generate_openapi (AUTHZ-CLIENT.md)", commit)
	return errors.New(out.String())
}

// The full commit that ref names in the connect repository, and the spec at
// that commit.
func connectSpec(connectDir string, ref string) (commit string, spec []byte, err error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", nil, unknown("%q is not a connect commit or ref", ref)
	}
	output, err := git(connectDir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", nil, unknown("the connect repository %s holds no commit %q (this never fetches): %w", connectDir, ref, err)
	}
	commit = strings.TrimSpace(string(output))
	spec, err = git(connectDir, "show", commit+":"+specPath)
	if err != nil {
		return "", nil, unknown("read %s at the connect commit %s: %w", specPath, commit, err)
	}
	return commit, spec, nil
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

// The pin's commit and its copy of the spec.
func readPin(pinDir string) (commit string, spec []byte, err error) {
	raw, err := os.ReadFile(filepath.Join(pinDir, pinFileName))
	if err != nil {
		return "", nil, unknown("read the pin: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		value, found := strings.CutPrefix(line, "connect ")
		if !found || commit != "" || !commitPattern.MatchString(value) {
			return "", nil, unknown("%s: want comment lines and one line connect <full commit>", filepath.Join(pinDir, pinFileName))
		}
		commit = value
	}
	if commit == "" {
		return "", nil, unknown("%s pins no connect commit", filepath.Join(pinDir, pinFileName))
	}
	spec, err = os.ReadFile(filepath.Join(pinDir, copyFileName))
	if err != nil {
		return "", nil, unknown("read the pinned spec: %w", err)
	}
	return commit, spec, nil
}

// The parts of a spec that check compares, each by name: an operation as
// "METHOD path", marked when the spec leaves it out of the public client
// (x-internal on it or its path item); a component schema by its name; and
// every other part (a top-level key, a component section other than schemas,
// a path item's keys other than its operations) by where it is.
type specParts struct {
	operations map[string]*yaml.Node
	schemas    map[string]*yaml.Node
	others     map[string]*yaml.Node
}

func parseSpec(spec []byte) (*specParts, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(spec, &document); err != nil {
		return nil, err
	}
	root := deref(&document)
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, errors.New("the spec is not a mapping")
	}
	parts := &specParts{
		operations: map[string]*yaml.Node{},
		schemas:    map[string]*yaml.Node{},
		others:     map[string]*yaml.Node{},
	}
	for key, value := range mapping(root) {
		switch key {
		case "paths":
			for path, item := range mapping(value) {
				internal := isInternal(item)
				for itemKey, itemValue := range mapping(item) {
					if !slices.Contains(operationMethods, itemKey) {
						parts.others["paths "+path+" "+itemKey] = itemValue
						continue
					}
					name := strings.ToUpper(itemKey) + " " + path
					if internal || isInternal(itemValue) {
						name += " (x-internal)"
					}
					parts.operations[name] = itemValue
				}
			}
		case "components":
			for section, entries := range mapping(value) {
				if section != "schemas" {
					parts.others["components "+section] = entries
					continue
				}
				for name, schema := range mapping(entries) {
					parts.schemas[name] = schema
				}
			}
		default:
			parts.others[key] = value
		}
	}
	return parts, nil
}

// The differences between two sets of parts, each a line: "+ name" added,
// "- name" removed, "~ name" changed. Sorted by name; an operation that only
// moved in or out of x-internal shows as removed under one name and added
// under the other.
func partDifferences(pinned map[string]*yaml.Node, current map[string]*yaml.Node) []string {
	names := []string{}
	for name := range pinned {
		names = append(names, name)
	}
	for name := range current {
		if _, ok := pinned[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	lines := []string{}
	for _, name := range names {
		pinnedNode, inPin := pinned[name]
		currentNode, inCurrent := current[name]
		switch {
		case !inCurrent:
			lines = append(lines, "- "+name)
		case !inPin:
			lines = append(lines, "+ "+name)
		case !nodesEqual(pinnedNode, currentNode):
			lines = append(lines, "~ "+name)
		}
	}
	return lines
}

func deref(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node != nil && node.Kind == yaml.DocumentNode && 0 < len(node.Content) {
		return deref(node.Content[0])
	}
	return node
}

// A mapping node's entries by key; nothing for any other node.
func mapping(node *yaml.Node) map[string]*yaml.Node {
	node = deref(node)
	entries := map[string]*yaml.Node{}
	if node == nil || node.Kind != yaml.MappingNode {
		return entries
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		entries[deref(node.Content[i]).Value] = node.Content[i+1]
	}
	return entries
}

func isInternal(node *yaml.Node) bool {
	marker, ok := mapping(node)["x-internal"]
	return ok && deref(marker).Value == "true"
}

// The same yaml content, whatever its position, style or comments.
func nodesEqual(a *yaml.Node, b *yaml.Node) bool {
	a, b = deref(a), deref(b)
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || a.ShortTag() != b.ShortTag() || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !nodesEqual(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}
