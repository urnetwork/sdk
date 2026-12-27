// Writes and checks the sdk's API spec pin, js/connect-spec-pin: copies of
// connect's api/bringyour.yml at one connect commit and of sidecar's
// api/sidecar.yml at one sidecar commit, byte for byte, and those commits. The
// js client is generated from the copies and checked against them (js/Makefile
// generate_openapi, check_openapi), never against a checkout, so a merge there
// alone does not change the sdk suite's verdict (owner 2026-12-21). The two
// specs are one API in two files, so they are pinned together: a connect commit
// from before Sidecar's routes had their own file goes with no sidecar commit,
// and is refused. Moving the pin is a deliberate sdk commit (AUTHZ-CLIENT.md,
// "The connect spec pin").
//
// Run from the sdk repo:
//
//	go run ./tools/connectspecpin update <connect commit> <sidecar commit>  # pin the specs at those commits
//	go run ./tools/connectspecpin verify                                    # each copy is exactly its commit's spec
//	go run ./tools/connectspecpin check [connect ref] [sidecar ref]         # the specs at the refs (HEAD) against the pin
//
// After update, make -C js generate_openapi writes the client from the new
// copies; check_openapi fails until it does. -connect and -sidecar name the
// repositories (../connect, ../sidecar) and -pin the pin's directory
// (js/connect-spec-pin). A spec is read with git alone, at a commit, never from
// a working tree, and nothing is fetched: a commit a repository does not hold
// cannot be read.
//
// Exit codes are those of tools/serverroutepin and the server's nightly lock
// check: check exits 0 when both specs at the refs are the pinned copies, 1 when
// one differs, listing the operations, schemas and other parts that differ, and
// 2 when it cannot tell. verify exits 0 when each copy is its commit's spec byte
// for byte, 1 when one is not, and 2 when it cannot tell. update exits 0 when it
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

// One of the two specs: its repository, by the name its commit has in the pin,
// where that repository is beside the sdk, the spec's path there, and the
// copy's name in the pin's directory.
type specSource struct {
	name         string
	dir          string
	specPath     string
	copyFileName string
}

const pinFileName = "pin.txt"

// The specs, in the order the pin, the generator and update's arguments have.
func specSources(connectDir string, sidecarDir string) []*specSource {
	return []*specSource{
		{name: "connect", dir: connectDir, specPath: "api/bringyour.yml", copyFileName: "bringyour.yml"},
		{name: "sidecar", dir: sidecarDir, specPath: "api/sidecar.yml", copyFileName: "sidecar.yml"},
	}
}

const pinHeader = `# The connect commit whose api/bringyour.yml is bringyour.yml beside this file,
# and the sidecar commit whose api/sidecar.yml is sidecar.yml, byte for byte.
# The sdk's js client is generated from the two copies and checked against them
# (js/Makefile generate_openapi, check_openapi), never against a checkout.
# Written by go run ./tools/connectspecpin update <connect commit> <sidecar
# commit>; do not edit these files by hand (AUTHZ-CLIENT.md, "The connect spec
# pin").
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
	sidecarDir := flags.String("sidecar", "../sidecar", "the sidecar repository")
	pinDir := flags.String("pin", "js/connect-spec-pin", "the pin's directory")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "usage: go run ./tools/connectspecpin [-connect dir] [-sidecar dir] [-pin dir] update <connect commit> <sidecar commit> | verify | check [connect ref] [sidecar ref]\n")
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

	sources := specSources(*connectDir, *sidecarDir)
	var err error
	switch command := arguments[0]; {
	case command == "update" && len(arguments) == 1+len(sources):
		err = update(sources, *pinDir, arguments[1:])
	case command == "verify" && len(arguments) == 1:
		err = verify(sources, *pinDir)
	case command == "check" && len(arguments) <= 1+len(sources):
		refs := []string{"HEAD", "HEAD"}
		copy(refs, arguments[1:])
		err = check(sources, *pinDir, refs)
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

func update(sources []*specSource, pinDir string, refs []string) error {
	pin := pinHeader
	specs := [][]byte{}
	for i, source := range sources {
		commit, spec, err := source.read(refs[i])
		if err != nil {
			return err
		}
		if _, err := parseSpec(spec); err != nil {
			return unknown("%s at the %s commit %s: %w", source.specPath, source.name, commit, err)
		}
		specs = append(specs, spec)
		pin += fmt.Sprintf("%s %s\n", source.name, commit)
	}
	if shared, err := sharedPaths(specs); err != nil {
		return err
	} else if 0 < len(shared) {
		return unknown("the two specs share %d paths (%s, ...): they are not one API in two files", len(shared), shared[0])
	}
	for i, source := range sources {
		if err := os.WriteFile(filepath.Join(pinDir, source.copyFileName), specs[i], 0o644); err != nil {
			return unknown("write the pinned spec: %w", err)
		}
	}
	if err := os.WriteFile(filepath.Join(pinDir, pinFileName), []byte(pin), 0o644); err != nil {
		return unknown("write the pin: %w", err)
	}
	fmt.Printf("%s: pinned the specs; now make -C js generate_openapi, and commit the pin with the client\n", pinDir)
	return nil
}

// The paths that more than one of the specs names, sorted.
func sharedPaths(specs [][]byte) ([]string, error) {
	counts := map[string]int{}
	for _, spec := range specs {
		var document yaml.Node
		if err := yaml.Unmarshal(spec, &document); err != nil {
			return nil, unknown("a spec does not parse: %w", err)
		}
		paths := mapping(mapping(&document)["paths"])
		if len(paths) == 0 {
			return nil, unknown("a spec names no path")
		}
		for path := range paths {
			counts[path] += 1
		}
	}
	shared := []string{}
	for path, count := range counts {
		if 1 < count {
			shared = append(shared, path)
		}
	}
	slices.Sort(shared)
	return shared, nil
}

func verify(sources []*specSource, pinDir string) error {
	pins, err := readPin(sources, pinDir)
	if err != nil {
		return err
	}
	for i, source := range sources {
		_, spec, err := source.read(pins[i].commit)
		if err != nil {
			return err
		}
		if !bytes.Equal(pins[i].spec, spec) {
			return fmt.Errorf("%s is not %s's %s at its commit %s: run go run ./tools/connectspecpin update %s %s", filepath.Join(pinDir, source.copyFileName), source.name, source.specPath, pins[i].commit, pins[0].commit, pins[1].commit)
		}
	}
	for i, source := range sources {
		fmt.Printf("%s is %s's %s at %s\n", filepath.Join(pinDir, source.copyFileName), source.name, source.specPath, pins[i].commit)
	}
	return nil
}

// Both specs are compared before the first difference is returned.
func check(sources []*specSource, pinDir string, refs []string) error {
	pins, err := readPin(sources, pinDir)
	if err != nil {
		return err
	}
	commits := []string{}
	differences := []string{}
	for i, source := range sources {
		commit, spec, err := source.read(refs[i])
		if err != nil {
			return err
		}
		commits = append(commits, commit)
		if bytes.Equal(pins[i].spec, spec) {
			fmt.Printf("%s at %s (%s) has the spec pinned at %s\n", source.name, refs[i], commit[:10], pins[i].commit[:10])
			continue
		}
		listed, err := source.differences(pins[i], refs[i], commit, spec)
		if err != nil {
			return err
		}
		differences = append(differences, listed)
	}
	if len(differences) == 0 {
		return nil
	}
	return fmt.Errorf("%sto move the pin: go run ./tools/connectspecpin update %s %s, then make -C js generate_openapi (AUTHZ-CLIENT.md)", strings.Join(differences, ""), commits[0], commits[1])
}

// What differs between the pinned copy and the spec at ref, a line each.
func (self *specSource) differences(pin *specPin, ref string, commit string, spec []byte) (string, error) {
	pinnedSpec, err := parseSpec(pin.spec)
	if err != nil {
		return "", unknown("the pinned spec: %w", err)
	}
	refSpec, err := parseSpec(spec)
	if err != nil {
		return "", unknown("%s at the %s commit %s: %w", self.specPath, self.name, commit, err)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s at %s (%s) has a spec other than the one pinned at %s, from the pin to %s:\n", self.name, ref, commit[:10], pin.commit[:10], self.name)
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
	return out.String(), nil
}

// The full commit that ref names in the spec's repository, and the spec at that
// commit.
func (self *specSource) read(ref string) (commit string, spec []byte, err error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", nil, unknown("%q is not a %s commit or ref", ref, self.name)
	}
	output, err := git(self.dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", nil, unknown("the %s repository %s holds no commit %q (this never fetches): %w", self.name, self.dir, ref, err)
	}
	commit = strings.TrimSpace(string(output))
	spec, err = git(self.dir, "show", commit+":"+self.specPath)
	if err != nil {
		return "", nil, unknown("read %s at the %s commit %s: %w", self.specPath, self.name, commit, err)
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

// A pinned copy and the commit it is of.
type specPin struct {
	commit string
	spec   []byte
}

// The pin of each source.
func readPin(sources []*specSource, pinDir string) ([]*specPin, error) {
	raw, err := os.ReadFile(filepath.Join(pinDir, pinFileName))
	if err != nil {
		return nil, unknown("read the pin: %w", err)
	}
	commits := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, commit, _ := strings.Cut(line, " ")
		known := slices.ContainsFunc(sources, func(source *specSource) bool { return source.name == name })
		if !known || commits[name] != "" || !commitPattern.MatchString(commit) {
			return nil, unknown("%s: want comment lines, one line connect <full commit> and one line sidecar <full commit>", filepath.Join(pinDir, pinFileName))
		}
		commits[name] = commit
	}
	pins := []*specPin{}
	for _, source := range sources {
		if commits[source.name] == "" {
			return nil, unknown("%s pins no %s commit", filepath.Join(pinDir, pinFileName), source.name)
		}
		spec, err := os.ReadFile(filepath.Join(pinDir, source.copyFileName))
		if err != nil {
			return nil, unknown("read the pinned spec: %w", err)
		}
		pins = append(pins, &specPin{commit: commits[source.name], spec: spec})
	}
	return pins, nil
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
