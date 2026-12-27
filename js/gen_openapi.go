//go:build ignore

/**
 * Generate the TypeScript API client from the OpenAPI specs of record.
 *
 *   go run gen_openapi.go            # regenerate src/generated/openapi.ts + client.ts
 *   go run gen_openapi.go -check     # exit 1 when the committed output is stale
 *   go run gen_openapi.go -spec PATH -sidecar-spec PATH # read other copies
 *
 * The specs of record are connect/api/bringyour.yml and, for Sidecar's routes,
 * sidecar/api/sidecar.yml. The sdk generates from its pinned copies of them,
 * connect-spec-pin/bringyour.yml and sidecar.yml (from sdk/js), byte for byte
 * the repositories' own at the commits in connect-spec-pin/pin.txt, never from
 * a checkout: a merge there alone changes neither the output nor -check's
 * verdict. go run ./tools/connectspecpin (from the sdk repo) moves the pin
 * (AUTHZ-CLIENT.md, "The connect spec pin"). The output is committed so npm
 * consumers build without either. An empty -sidecar-spec reads one spec alone.
 *
 * The client is the public api, as ur.io publishes the spec
 * (mmm ur.io/react/scripts/publishable-spec.mjs): an operation marked
 * `x-internal: true`, on itself or on its path item, is left out, and so is
 * every component schema that nothing published reaches. A schema is
 * published when the document without its x-internal operations (and without
 * the paths they leave empty) points at it, by a `$ref` or by a
 * `#/components/<section>/<name>` pointer in any string, directly or through
 * another component that is published. A non-boolean `x-internal` is
 * refused, so a marker the generator cannot read never publishes a route.
 *
 * Of sidecar.yml the client takes only the operations marked
 * `x-js-client: true`: the others are called by a sidecar with its own
 * credentials, some at hosts of their own. They join bringyour.yml's
 * operations at the end, in document order, and with them the components they
 * reach. A path in both specs, a component that is not the same in both, and a
 * default security that differs are refused.
 *
 * A parameter marked `x-request-option: true` is a per-call header, not an
 * input of the operation (the idempotency key): the method does not take it
 * positionally, so an operation that adds one keeps its signature, and its
 * doc comment says to send it in `options.headers`. The marker is a YAML
 * boolean on an optional header; anything else is refused.
 *
 * The output is a pure function of the specs' bytes: document order is kept
 * (yaml.Node, never a Go map), nothing depends on time or the environment.
 */

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const defaultSpecPath = "connect-spec-pin/bringyour.yml"
const defaultSidecarSpecPath = "connect-spec-pin/sidecar.yml"

const typesOutPath = "src/generated/openapi.ts"
const clientOutPath = "src/generated/client.ts"

func main() {
	specPath := flag.String("spec", defaultSpecPath, "path to the OpenAPI spec (bringyour.yml)")
	sidecarSpecPath := flag.String("sidecar-spec", defaultSidecarSpecPath, "path to Sidecar's OpenAPI spec (sidecar.yml), or empty for none")
	check := flag.Bool("check", false, "compare against the committed output instead of writing it")
	flag.Parse()

	specBytes, err := os.ReadFile(*specPath)
	if err != nil {
		abs, _ := filepath.Abs(*specPath)
		fail("cannot read the OpenAPI spec at %s (%s): %v\n"+
			"  the sdk's pinned copy of connect/api/bringyour.yml is connect-spec-pin/bringyour.yml;\n"+
			"  run from sdk/js, or pass -spec PATH / OPENAPI_SPEC=PATH",
			*specPath, abs, err)
	}

	var sidecarSpecBytes []byte
	if *sidecarSpecPath != "" {
		sidecarSpecBytes, err = os.ReadFile(*sidecarSpecPath)
		if err != nil {
			fail("cannot read Sidecar's OpenAPI spec at %s: %v\n"+
				"  the sdk's pinned copy of sidecar/api/sidecar.yml is connect-spec-pin/sidecar.yml;\n"+
				"  run from sdk/js, or pass -sidecar-spec PATH / OPENAPI_SIDECAR_SPEC=PATH",
				*sidecarSpecPath, err)
		}
	}

	g, err := newGenerator(specBytes, sidecarSpecBytes)
	if err != nil {
		fail("%v", err)
	}
	types, client, err := g.generate()
	if err != nil {
		fail("%v", err)
	}

	outputs := []struct {
		path    string
		content []byte
	}{
		{typesOutPath, types},
		{clientOutPath, client},
	}

	if *check {
		stale := []string{}
		for _, out := range outputs {
			current, err := os.ReadFile(out.path)
			if err != nil || !bytes.Equal(current, out.content) {
				stale = append(stale, out.path)
			}
		}
		if 0 < len(stale) {
			fail("generated OpenAPI client is stale: %s\n  regenerate with `make generate_openapi` (go run gen_openapi.go) and commit the result",
				strings.Join(stale, ", "))
		}
		fmt.Printf("OpenAPI client is up to date with %s (%d operations; %d x-internal operations%s left out)\n",
			specNames(*specPath, *sidecarSpecPath), g.operationCount, g.internalCount, g.sidecarNote())
		return
	}

	for _, out := range outputs {
		if err := os.MkdirAll(filepath.Dir(out.path), 0755); err != nil {
			fail("%v", err)
		}
		if err := os.WriteFile(out.path, out.content, 0644); err != nil {
			fail("%v", err)
		}
	}
	fmt.Printf("Generated the OpenAPI client from %s (%d operations, %d schemas; left out %d x-internal operations%s and %d schemas nothing published reaches)\n",
		specNames(*specPath, *sidecarSpecPath), g.operationCount, g.schemaCount, g.internalCount, g.sidecarNote(), len(g.droppedSchemas))
}

// The sidecar's own operations left out, or "" where there are none.
func (g *generator) sidecarNote() string {
	if g.sidecarCount == 0 {
		return ""
	}
	return fmt.Sprintf(" and %d of a sidecar's own", g.sidecarCount)
}

func specNames(paths ...string) string {
	names := []string{}
	for _, path := range paths {
		if path != "" {
			names = append(names, path)
		}
	}
	return strings.Join(names, " and ")
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen_openapi: "+format+"\n", args...)
	os.Exit(1)
}

/*
 * yaml.Node helpers — the node tree keeps document order
 */

func deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n != nil && n.Kind == yaml.DocumentNode && 0 < len(n.Content) {
		return deref(n.Content[0])
	}
	return n
}

type pair struct {
	key   string
	value *yaml.Node
}

func pairs(n *yaml.Node) []pair {
	n = deref(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	out := make([]pair, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		out = append(out, pair{deref(n.Content[i]).Value, deref(n.Content[i+1])})
	}
	return out
}

func get(n *yaml.Node, key string) *yaml.Node {
	for _, p := range pairs(n) {
		if p.key == key {
			return p.value
		}
	}
	return nil
}

func items(n *yaml.Node) []*yaml.Node {
	n = deref(n)
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	out := make([]*yaml.Node, 0, len(n.Content))
	for _, c := range n.Content {
		out = append(out, deref(c))
	}
	return out
}

func str(n *yaml.Node) string {
	n = deref(n)
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func isTrue(n *yaml.Node) bool {
	return str(n) == "true"
}

// literal renders a scalar as a TypeScript literal type
func literal(n *yaml.Node) (string, error) {
	n = deref(n)
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("const/enum value at line %d is not a scalar", lineOf(n))
	}
	switch n.Tag {
	case "!!int", "!!float":
		return n.Value, nil
	case "!!bool":
		return n.Value, nil
	case "!!null":
		return "null", nil
	default:
		return jsonString(n.Value), nil
	}
}

func lineOf(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Line
}

func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(s)
	return strings.TrimRight(buf.String(), "\n")
}

/*
 * naming
 */

var identRe = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)
var wordRe = regexp.MustCompile(`[A-Za-z0-9]+`)

func propKey(name string) string {
	if identRe.MatchString(name) {
		return name
	}
	return jsonString(name)
}

// methodName normalizes an operationId to camelCase. The spec mixes styles
// ("Auth Login", "Stats Providers Last N hours", "authNetworkCreate",
// "My IP Info"); words are split on non-alphanumerics, an all-caps word is
// treated as an acronym ("IP" -> "Ip"), and a word already in camelCase keeps
// its inner capitals.
func methodName(operationId string) string {
	words := wordRe.FindAllString(operationId, -1)
	var sb strings.Builder
	for i, w := range words {
		if 1 < len(w) && w == strings.ToUpper(w) {
			w = w[:1] + strings.ToLower(w[1:])
		}
		if i == 0 {
			sb.WriteString(strings.ToLower(w[:1]) + w[1:])
		} else {
			sb.WriteString(strings.ToUpper(w[:1]) + w[1:])
		}
	}
	return sb.String()
}

// members of the hand-written base class a generated method must not shadow
var reservedMethodNames = map[string]bool{
	"constructor": true,
	"request":     true,
	"call":        true,
	"setToken":    true,
	"baseURL":     true,
	"config":      true,
}

/*
 * the generator
 */

type generator struct {
	root        *yaml.Node
	specSha     string
	specVersion string
	// the published component schemas: the only ones emitted, and the only
	// ones a $ref in the output may name
	schemaNames    map[string]bool
	droppedSchemas []string
	// the operation nodes left out: marked x-internal, on themselves or their
	// path item, or a sidecar's own (sidecarOps)
	internalOps   map[*yaml.Node]bool
	internalCount int
	// the operations of sidecar.yml a sidecar calls and the client does not
	sidecarOps     map[*yaml.Node]bool
	sidecarCount   int
	schemaCount    int
	operationCount int
	globalSecurity *yaml.Node
}

func parseSpec(specBytes []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(specBytes, &doc); err != nil {
		return nil, fmt.Errorf("the OpenAPI spec is not valid yaml: %w", err)
	}
	root := deref(&doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the OpenAPI spec has no top-level mapping")
	}
	if v := str(get(root, "openapi")); !strings.HasPrefix(v, "3.") {
		return nil, fmt.Errorf("unsupported OpenAPI version %q (want 3.x)", v)
	}
	return root, nil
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

// Joins the paths and components of Sidecar's spec to the end of g's root's, and records the operations the client
// does not carry: every one without `x-js-client: true`.
func (g *generator) joinSidecar(sidecar *yaml.Node) error {
	if !nodesEqual(get(sidecar, "security"), get(g.root, "security")) {
		return fmt.Errorf("the two specs' default security differs")
	}
	paths := get(g.root, "paths")
	if paths == nil || paths.Kind != yaml.MappingNode {
		return fmt.Errorf("the OpenAPI spec has no paths")
	}
	marked := 0
	for _, pathPair := range pairs(get(sidecar, "paths")) {
		if get(paths, pathPair.key) != nil {
			return fmt.Errorf("%s is in both specs", pathPair.key)
		}
		for _, m := range httpMethods {
			opNode := get(pathPair.value, m)
			if opNode == nil {
				continue
			}
			inClient, err := booleanMarker(opNode, "x-js-client")
			if err != nil {
				return fmt.Errorf("%s %s: %w", strings.ToUpper(m), pathPair.key, err)
			}
			if inClient {
				marked += 1
				if get(pathPair.value, "servers") != nil {
					return fmt.Errorf("%s is x-js-client at a server of its own, and the client has one server", pathPair.key)
				}
			} else {
				g.sidecarOps[opNode] = true
			}
		}
		paths.Content = append(paths.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: pathPair.key}, pathPair.value)
	}
	if marked == 0 {
		return fmt.Errorf("Sidecar's spec marks no operation x-js-client")
	}
	components := get(g.root, "components")
	for _, section := range pairs(get(sidecar, "components")) {
		into := get(components, section.key)
		if into == nil {
			into = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			components.Content = append(components.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: section.key}, into)
		}
		for _, component := range pairs(section.value) {
			if other := get(into, component.key); other != nil {
				if !nodesEqual(other, component.value) {
					return fmt.Errorf("components/%s/%s differs between the two specs", section.key, component.key)
				}
				continue
			}
			into.Content = append(into.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: component.key}, component.value)
		}
	}
	return nil
}

// sidecarSpecBytes is nil where there is one spec.
func newGenerator(specBytes []byte, sidecarSpecBytes []byte) (*generator, error) {
	root, err := parseSpec(specBytes)
	if err != nil {
		return nil, err
	}
	// of both specs, the hash of their bytes one after the other
	sum := sha256.Sum256(append(append([]byte{}, specBytes...), sidecarSpecBytes...))
	g := &generator{
		root:           root,
		specSha:        hex.EncodeToString(sum[:]),
		specVersion:    str(get(get(root, "info"), "version")),
		schemaNames:    map[string]bool{},
		internalOps:    map[*yaml.Node]bool{},
		sidecarOps:     map[*yaml.Node]bool{},
		globalSecurity: get(root, "security"),
	}
	if sidecarSpecBytes != nil {
		sidecar, err := parseSpec(sidecarSpecBytes)
		if err != nil {
			return nil, fmt.Errorf("Sidecar's spec: %w", err)
		}
		if err := g.joinSidecar(sidecar); err != nil {
			return nil, err
		}
	}
	for _, p := range pairs(get(get(root, "components"), "schemas")) {
		if !identRe.MatchString(p.key) {
			return nil, fmt.Errorf("schema name %q is not a TypeScript identifier", p.key)
		}
	}
	if err := g.markInternal(); err != nil {
		return nil, err
	}
	published := g.publishedComponents()
	for _, p := range pairs(get(get(root, "components"), "schemas")) {
		if published["schemas/"+p.key] {
			g.schemaNames[p.key] = true
		} else {
			g.droppedSchemas = append(g.droppedSchemas, p.key)
		}
	}
	return g, nil
}

/*
 * the public api: what is left once the x-internal operations are gone
 */

// internalMarker reads the `x-internal` marker of an operation or a path
// item. Absent is false. Anything but a YAML boolean is refused: a quoted
// "true" or a `yes` would otherwise publish a route its author meant to keep
// out.
func internalMarker(n *yaml.Node) (bool, error) {
	return booleanMarker(n, "x-internal")
}

// Reads the extension marker `key` of n, as internalMarker reads `x-internal`.
// Absent is false; anything but a YAML boolean is refused.
func booleanMarker(n *yaml.Node, key string) (bool, error) {
	marker := get(n, key)
	if marker == nil {
		return false, nil
	}
	var value bool
	if marker.Kind != yaml.ScalarNode || marker.Tag != "!!bool" || marker.Decode(&value) != nil {
		return false, fmt.Errorf("%s at line %d is not a boolean", key, lineOf(marker))
	}
	return value, nil
}

// markInternal records every operation marked x-internal, on itself or on its
// path item, after checking each marker is readable, and every operation of
// sidecar.yml that is not the client's.
func (g *generator) markInternal() error {
	for _, pathPair := range pairs(get(g.root, "paths")) {
		pathInternal, err := internalMarker(pathPair.value)
		if err != nil {
			return fmt.Errorf("%s: %w", pathPair.key, err)
		}
		for _, m := range httpMethods {
			opNode := get(pathPair.value, m)
			if opNode == nil {
				continue
			}
			opInternal, err := internalMarker(opNode)
			if err != nil {
				return fmt.Errorf("%s %s: %w", strings.ToUpper(m), pathPair.key, err)
			}
			if pathInternal || opInternal {
				g.internalOps[opNode] = true
				g.internalCount += 1
			} else if g.sidecarOps[opNode] {
				g.internalOps[opNode] = true
				g.sidecarCount += 1
			}
		}
	}
	return nil
}

// a component pointer in any string: a $ref, a discriminator mapping, or prose
// that spells one out (the pattern publishable-spec.mjs reads)
var componentPointerRe = regexp.MustCompile("#/components/([^/\\s\"'`#]+)/([A-Za-z0-9._-]*[A-Za-z0-9_-])")

// pointers adds every component the strings under n point at to found, as
// "<section>/<name>". Mapping keys are names, not pointers, and are not read.
func pointers(n *yaml.Node, found map[string]bool, seen map[*yaml.Node]bool) {
	n = deref(n)
	if n == nil || seen[n] {
		return
	}
	seen[n] = true
	switch n.Kind {
	case yaml.ScalarNode:
		for _, match := range componentPointerRe.FindAllStringSubmatch(n.Value, -1) {
			found[match[1]+"/"+match[2]] = true
		}
	case yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			pointers(n.Content[i], found, seen)
		}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			pointers(c, found, seen)
		}
	}
}

func isHttpMethod(key string) bool {
	for _, m := range httpMethods {
		if key == m {
			return true
		}
	}
	return false
}

// publishedComponents is every component the public api reaches, as
// "<section>/<name>": what the document outside `components` points at once
// the x-internal operations are gone, and what those components point at in
// turn. A path whose every operation is x-internal goes whole, with its
// path-level keys.
func (g *generator) publishedComponents() map[string]bool {
	found := map[string]bool{}
	seen := map[*yaml.Node]bool{}
	for _, top := range pairs(g.root) {
		switch top.key {
		case "components":
		case "paths":
			for _, pathPair := range pairs(top.value) {
				hasInternal := false
				hasPublished := false
				for _, p := range pairs(pathPair.value) {
					if isHttpMethod(p.key) {
						if g.internalOps[p.value] {
							hasInternal = true
						} else {
							hasPublished = true
						}
					}
				}
				if hasInternal && !hasPublished {
					continue
				}
				for _, p := range pairs(pathPair.value) {
					if !g.internalOps[p.value] {
						pointers(p.value, found, seen)
					}
				}
			}
		default:
			pointers(top.value, found, seen)
		}
	}

	components := get(g.root, "components")
	reached := map[string]bool{}
	queue := []string{}
	for c := range found {
		queue = append(queue, c)
	}
	for 0 < len(queue) {
		c := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if reached[c] {
			continue
		}
		reached[c] = true
		section, name, _ := strings.Cut(c, "/")
		next := map[string]bool{}
		pointers(get(get(components, section), name), next, map[*yaml.Node]bool{})
		for n := range next {
			if !reached[n] {
				queue = append(queue, n)
			}
		}
	}
	return reached
}

func (g *generator) header(sb *strings.Builder) {
	sb.WriteString("// Auto-generated from the URnetwork OpenAPI specs (connect/api/bringyour.yml, sidecar/api/sidecar.yml)\n")
	sb.WriteString("// DO NOT EDIT - Generated by: go run gen_openapi.go (make generate_openapi)\n")
	sb.WriteString("// The public api: x-internal operations, those only a sidecar calls, and the schemas only they reach, are left out\n")
	sb.WriteString(fmt.Sprintf("// spec version: %s\n", g.specVersion))
	sb.WriteString(fmt.Sprintf("// spec sha256: %s\n", g.specSha))
	sb.WriteString("\n")
	sb.WriteString("/* eslint-disable */\n\n")
}

func docComment(sb *strings.Builder, indent string, lines ...string) {
	text := strings.TrimSpace(strings.Join(lines, "\n\n"))
	if text == "" {
		return
	}
	text = strings.ReplaceAll(text, "*/", "*\\/")
	sb.WriteString(indent + "/**\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			sb.WriteString(indent + " *\n")
		} else {
			sb.WriteString(indent + " * " + line + "\n")
		}
	}
	sb.WriteString(indent + " */\n")
}

// refName resolves a local schema $ref
func (g *generator) refName(ref string) (string, error) {
	const prefix = "#/components/schemas/"
	if !strings.HasPrefix(ref, prefix) {
		return "", fmt.Errorf("unsupported $ref %q (only %s* is supported)", ref, prefix)
	}
	name := strings.TrimPrefix(ref, prefix)
	if !g.schemaNames[name] {
		if get(get(get(g.root, "components"), "schemas"), name) != nil {
			// published output reaching a schema the reachability walk left
			// out: refuse rather than emit a type that names nothing
			return "", fmt.Errorf("$ref %q names a schema left out as unpublished", ref)
		}
		return "", fmt.Errorf("dangling $ref %q", ref)
	}
	return name, nil
}

func needsParens(t string) bool {
	depth := 0
	for _, r := range t {
		switch r {
		case '{', '(', '<', '[':
			depth += 1
		case '}', ')', '>', ']':
			depth -= 1
		case '|', '&':
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

func wrap(t string) string {
	if needsParens(t) {
		return "(" + t + ")"
	}
	return t
}

func joinTypes(types []string, sep string) string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range types {
		if sep == " & " {
			t = wrap(t)
		} else if strings.Contains(t, " & ") && needsParens(t) {
			t = "(" + t + ")"
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if len(out) == 1 {
		return out[0]
	}
	return strings.Join(out, sep)
}

// tsType renders a schema as a TypeScript type expression. indent is the
// indentation of the line the expression starts on.
func (g *generator) tsType(s *yaml.Node, indent string) (string, error) {
	s = deref(s)
	if s == nil {
		return "unknown", nil
	}
	if s.Kind == yaml.ScalarNode {
		// boolean schemas (3.1): true = anything, false = nothing
		if s.Value == "false" {
			return "never", nil
		}
		return "unknown", nil
	}
	if s.Kind != yaml.MappingNode {
		return "", fmt.Errorf("schema at line %d is not a mapping", s.Line)
	}

	if ref := get(s, "$ref"); ref != nil {
		// 3.1 allows sibling keywords (description); the ref is the type
		return g.refName(str(ref))
	}

	if c := get(s, "const"); c != nil {
		return literal(c)
	}
	if e := get(s, "enum"); e != nil {
		values := []string{}
		for _, v := range items(e) {
			lit, err := literal(v)
			if err != nil {
				return "", err
			}
			values = append(values, lit)
		}
		if len(values) == 0 {
			return "never", nil
		}
		return joinTypes(values, " | "), nil
	}

	// the object/array/primitive shape the schema itself declares
	base, err := g.baseType(s, indent)
	if err != nil {
		return "", err
	}
	hasOwnShape := get(s, "properties") != nil || get(s, "additionalProperties") != nil

	for _, combinator := range []string{"oneOf", "anyOf"} {
		if members := get(s, combinator); members != nil {
			union := []string{}
			for _, m := range items(members) {
				t, err := g.tsType(m, indent)
				if err != nil {
					return "", err
				}
				union = append(union, t)
			}
			u := joinTypes(union, " | ")
			if hasOwnShape {
				return joinTypes([]string{base, u}, " & "), nil
			}
			return u, nil
		}
	}
	if members := get(s, "allOf"); members != nil {
		parts := []string{}
		for _, m := range items(members) {
			t, err := g.tsType(m, indent)
			if err != nil {
				return "", err
			}
			parts = append(parts, t)
		}
		if hasOwnShape {
			parts = append(parts, base)
		}
		return joinTypes(parts, " & "), nil
	}
	return base, nil
}

func (g *generator) baseType(s *yaml.Node, indent string) (string, error) {
	typeNode := get(s, "type")
	var typeNames []string
	if typeNode != nil && typeNode.Kind == yaml.SequenceNode {
		for _, t := range items(typeNode) {
			typeNames = append(typeNames, str(t))
		}
	} else if typeNode != nil {
		typeNames = []string{str(typeNode)}
	} else if get(s, "properties") != nil || get(s, "additionalProperties") != nil {
		typeNames = []string{"object"}
	} else if get(s, "items") != nil {
		typeNames = []string{"array"}
	}
	if len(typeNames) == 0 {
		return "unknown", nil
	}
	out := []string{}
	for _, t := range typeNames {
		switch t {
		case "string":
			if str(get(s, "format")) == "binary" {
				out = append(out, "Blob")
			} else {
				out = append(out, "string")
			}
		case "integer", "number":
			out = append(out, "number")
		case "boolean":
			out = append(out, "boolean")
		case "null":
			out = append(out, "null")
		case "array":
			itemType, err := g.tsType(get(s, "items"), indent)
			if err != nil {
				return "", err
			}
			if identRe.MatchString(itemType) {
				out = append(out, itemType+"[]")
			} else {
				out = append(out, "Array<"+itemType+">")
			}
		case "object":
			t, err := g.objectType(s, indent)
			if err != nil {
				return "", err
			}
			out = append(out, t)
		default:
			return "", fmt.Errorf("unsupported schema type %q at line %d", t, s.Line)
		}
	}
	return joinTypes(out, " | "), nil
}

func (g *generator) objectType(s *yaml.Node, indent string) (string, error) {
	props := pairs(get(s, "properties"))
	ap := get(s, "additionalProperties")

	var apType string
	if ap != nil {
		if ap.Kind == yaml.ScalarNode {
			if isTrue(ap) {
				apType = "unknown"
			}
		} else {
			t, err := g.tsType(ap, indent)
			if err != nil {
				return "", err
			}
			apType = t
		}
	}

	if len(props) == 0 {
		if apType == "" {
			if ap != nil && !isTrue(ap) {
				// additionalProperties: false and no properties
				return "Record<string, never>", nil
			}
			return "Record<string, unknown>", nil
		}
		return "Record<string, " + apType + ">", nil
	}

	body, err := g.objectBody(s, indent)
	if err != nil {
		return "", err
	}
	t := "{\n" + body + indent + "}"
	if apType != "" {
		t = t + " & Record<string, " + apType + ">"
	}
	return t, nil
}

// objectBody renders the property lines of an object schema (without braces)
func (g *generator) objectBody(s *yaml.Node, indent string) (string, error) {
	required := map[string]bool{}
	for _, r := range items(get(s, "required")) {
		required[str(r)] = true
	}
	inner := indent + "  "
	var sb strings.Builder
	for _, p := range pairs(get(s, "properties")) {
		t, err := g.tsType(p.value, inner)
		if err != nil {
			return "", fmt.Errorf("property %q: %w", p.key, err)
		}
		docComment(&sb, inner, str(get(p.value, "description")))
		optional := "?"
		if required[p.key] {
			optional = ""
		}
		sb.WriteString(fmt.Sprintf("%s%s%s: %s;\n", inner, propKey(p.key), optional, t))
	}
	return sb.String(), nil
}

func isPlainObject(s *yaml.Node) bool {
	s = deref(s)
	if s == nil || s.Kind != yaml.MappingNode {
		return false
	}
	for _, k := range []string{"$ref", "oneOf", "anyOf", "allOf", "enum", "const"} {
		if get(s, k) != nil {
			return false
		}
	}
	if t := get(s, "type"); t != nil && (t.Kind != yaml.ScalarNode || str(t) != "object") {
		return false
	}
	ap := get(s, "additionalProperties")
	if ap != nil && !(ap.Kind == yaml.ScalarNode && !isTrue(ap)) {
		return false
	}
	return 0 < len(pairs(get(s, "properties")))
}

/*
 * operations
 */

type param struct {
	name        string
	in          string
	required    bool
	tsType      string
	description string
}

type operation struct {
	operationId string
	method      string
	name        string
	httpMethod  string
	path        string
	summary     string
	description string
	auth        string
	deprecated  bool
	tags        []string

	params []param
	// the headers marked x-request-option: documented, sent in options.headers
	optionHeaders []param

	bodyType     string // "", json, scim, form, ndjson, binary
	bodyTS       string
	bodyRequired bool
	bodyInline   bool

	responseType   string // none, json, text, blob
	responseTS     string
	responseInline bool
}

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

func (g *generator) authScheme(security *yaml.Node) (string, error) {
	if security == nil {
		security = g.globalSecurity
	}
	reqs := items(security)
	if len(reqs) == 0 {
		return "none", nil
	}
	// an empty requirement ({}) next to BearerAuth makes the bearer optional:
	// anonymous callers are served, and a token adds caller-specific fields
	optional := false
	for _, req := range reqs {
		if len(pairs(req)) == 0 {
			optional = true
		}
	}
	// the first requirement that names a scheme decides
	for _, req := range reqs {
		for _, p := range pairs(req) {
			switch p.key {
			// NetworkJwtAuth is the same Authorization: Bearer header taking a
			// network sign-in alone (AN-12): the configured token is the
			// network JWT, and the server refuses an API key or a client JWT
			case "BearerAuth", "NetworkJwtAuth":
				if optional {
					return "optional", nil
				}
				return "bearer", nil
			case "AdminBearerAuth":
				return "admin", nil
			case "OperatorSecret":
				return "operator", nil
			case "BrevoWebhookAuth":
				return "basic", nil
			default:
				return "", fmt.Errorf("unknown security scheme %q", p.key)
			}
		}
	}
	return "none", nil
}

func (g *generator) operations() ([]*operation, error) {
	ops := []*operation{}
	names := map[string]string{}
	for _, pathPair := range pairs(get(g.root, "paths")) {
		path := pathPair.key
		pathItem := pathPair.value
		pathParams := items(get(pathItem, "parameters"))
		for _, m := range httpMethods {
			opNode := get(pathItem, m)
			if opNode == nil || g.internalOps[opNode] {
				// an x-internal operation is not read at all: the public
				// client has no method, type or schema for it
				continue
			}
			op, err := g.operation(path, m, opNode, pathParams)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", strings.ToUpper(m), path, err)
			}
			if prev, ok := names[op.name]; ok {
				return nil, fmt.Errorf("operationId %q and %q both normalize to %s", prev, op.operationId, op.name)
			}
			if reservedMethodNames[op.name] {
				return nil, fmt.Errorf("operationId %q normalizes to the reserved client member %s", op.operationId, op.name)
			}
			names[op.name] = op.operationId
			ops = append(ops, op)
		}
	}
	return ops, nil
}

var pathParamRe = regexp.MustCompile(`\{([^}]+)\}`)

// parameterRef resolves a shared parameter, `#/components/parameters/<name>`.
// That is the only $ref form a parameter may use, and its target must be a
// parameter object, not another $ref.
func (g *generator) parameterRef(ref string) (*yaml.Node, error) {
	const prefix = "#/components/parameters/"
	if !strings.HasPrefix(ref, prefix) {
		return nil, fmt.Errorf("parameter $ref %q is not supported", ref)
	}
	// a JSON pointer token: ~1 is "/" and ~0 is "~", in that order
	name := strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(ref, prefix), "~1", "/"), "~0", "~")
	p := get(get(get(g.root, "components"), "parameters"), name)
	if p == nil {
		return nil, fmt.Errorf("parameter $ref %q does not resolve", ref)
	}
	if get(p, "$ref") != nil {
		return nil, fmt.Errorf("parameter $ref %q resolves to another $ref", ref)
	}
	return p, nil
}

func (g *generator) operation(path string, m string, opNode *yaml.Node, pathParams []*yaml.Node) (*operation, error) {
	op := &operation{
		operationId: str(get(opNode, "operationId")),
		httpMethod:  strings.ToUpper(m),
		path:        path,
		summary:     strings.TrimSpace(str(get(opNode, "summary"))),
		description: strings.TrimSpace(str(get(opNode, "description"))),
		deprecated:  isTrue(get(opNode, "deprecated")),
	}
	for _, t := range items(get(opNode, "tags")) {
		op.tags = append(op.tags, str(t))
	}
	if op.operationId == "" {
		return nil, fmt.Errorf("missing operationId")
	}
	op.name = methodName(op.operationId)
	if op.name == "" || !identRe.MatchString(op.name) {
		return nil, fmt.Errorf("operationId %q does not normalize to an identifier", op.operationId)
	}

	auth, err := g.authScheme(get(opNode, "security"))
	if err != nil {
		return nil, err
	}
	op.auth = auth

	// parameters: operation-level override path-level by (name, in)
	merged := []*yaml.Node{}
	index := map[string]int{}
	for _, list := range [][]*yaml.Node{pathParams, items(get(opNode, "parameters"))} {
		for _, p := range list {
			if ref := get(p, "$ref"); ref != nil {
				resolved, err := g.parameterRef(str(ref))
				if err != nil {
					return nil, err
				}
				p = resolved
			}
			key := str(get(p, "in")) + ":" + str(get(p, "name"))
			if i, ok := index[key]; ok {
				merged[i] = p
			} else {
				index[key] = len(merged)
				merged = append(merged, p)
			}
		}
	}
	declaredPath := map[string]bool{}
	for _, p := range merged {
		in := str(get(p, "in"))
		name := str(get(p, "name"))
		switch in {
		case "path", "query", "header":
		default:
			return nil, fmt.Errorf("parameter %q in %q is not supported", name, in)
		}
		option, err := booleanMarker(p, "x-request-option")
		if err != nil {
			return nil, fmt.Errorf("parameter %q: %w", name, err)
		}
		if option {
			// options.headers carries headers only, and a required input
			// must stay in the signature
			if in != "header" || isTrue(get(p, "required")) {
				return nil, fmt.Errorf("parameter %q: x-request-option marks an optional header only", name)
			}
			op.optionHeaders = append(op.optionHeaders, param{
				name:        name,
				in:          in,
				description: strings.TrimSpace(str(get(p, "description"))),
			})
			continue
		}
		t, err := g.tsType(get(p, "schema"), "      ")
		if err != nil {
			return nil, fmt.Errorf("parameter %q: %w", name, err)
		}
		required := isTrue(get(p, "required")) || in == "path"
		if in == "path" {
			declaredPath[name] = true
		}
		op.params = append(op.params, param{
			name:        name,
			in:          in,
			required:    required,
			tsType:      t,
			description: strings.TrimSpace(str(get(p, "description"))),
		})
	}
	for _, match := range pathParamRe.FindAllStringSubmatch(path, -1) {
		if !declaredPath[match[1]] {
			return nil, fmt.Errorf("path parameter {%s} is not declared", match[1])
		}
	}

	// request body: prefer json, then scim (a team IdP's SCIM 2.0 resources,
	// JSON sent as application/scim+json, RFC 7644 section 3.1), form,
	// ndjson, binary
	if rb := get(opNode, "requestBody"); rb != nil {
		if ref := get(rb, "$ref"); ref != nil {
			return nil, fmt.Errorf("requestBody $ref %q is not supported", str(ref))
		}
		content := get(rb, "content")
		op.bodyRequired = isTrue(get(rb, "required"))
		for _, candidate := range []struct {
			contentType string
			bodyType    string
		}{
			{"application/json", "json"},
			{"application/scim+json", "scim"},
			{"application/x-www-form-urlencoded", "form"},
			{"application/x-ndjson", "ndjson"},
			{"application/octet-stream", "binary"},
		} {
			media := get(content, candidate.contentType)
			if media == nil {
				continue
			}
			op.bodyType = candidate.bodyType
			schema := get(media, "schema")
			switch candidate.bodyType {
			case "binary":
				op.bodyTS = "BodyInit"
			case "ndjson":
				op.bodyTS = "string"
			default:
				t, err := g.tsType(schema, "    ")
				if err != nil {
					return nil, fmt.Errorf("requestBody: %w", err)
				}
				op.bodyTS = t
				op.bodyInline = get(schema, "$ref") == nil
			}
			break
		}
		if op.bodyType == "" {
			ct := []string{}
			for _, p := range pairs(content) {
				ct = append(ct, p.key)
			}
			return nil, fmt.Errorf("requestBody content types %v are not supported", ct)
		}
	}

	// response: the first 2xx in document order
	op.responseType = "none"
	op.responseTS = "void"
	for _, rp := range pairs(get(opNode, "responses")) {
		if !strings.HasPrefix(rp.key, "2") {
			continue
		}
		if ref := get(rp.value, "$ref"); ref != nil {
			return nil, fmt.Errorf("response $ref %q is not supported", str(ref))
		}
		content := get(rp.value, "content")
		if media := get(content, "application/json"); media != nil {
			schema := get(media, "schema")
			t, err := g.tsType(schema, "    ")
			if err != nil {
				return nil, fmt.Errorf("response %s: %w", rp.key, err)
			}
			op.responseType = "json"
			op.responseTS = t
			op.responseInline = get(schema, "$ref") == nil
		} else {
			for _, p := range pairs(content) {
				switch {
				case p.key == "text/plain" || p.key == "application/x-ndjson":
					op.responseType = "text"
					op.responseTS = "string"
				case strings.HasPrefix(p.key, "image/") || p.key == "application/octet-stream" || p.key == "application/pdf":
					op.responseType = "blob"
					op.responseTS = "Blob"
				default:
					return nil, fmt.Errorf("response %s content type %q is not supported", rp.key, p.key)
				}
				break
			}
		}
		break
	}
	return op, nil
}

func (op *operation) paramsType() string {
	if len(op.params) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("{\n")
	for _, p := range op.params {
		docComment(&sb, "      ", strings.TrimSpace(p.in+" parameter. "+p.description))
		optional := "?"
		if p.required {
			optional = ""
		}
		sb.WriteString(fmt.Sprintf("      %s%s: %s;\n", propKey(p.name), optional, p.tsType))
	}
	sb.WriteString("    }")
	return sb.String()
}

func (op *operation) paramsRequired() bool {
	for _, p := range op.params {
		if p.required {
			return true
		}
	}
	// a params object followed by a body argument is positional, so it is
	// always passed (possibly as {})
	return op.bodyType != ""
}

func (op *operation) docLines() []string {
	lines := []string{}
	if op.summary != "" {
		lines = append(lines, op.summary)
	}
	if op.description != "" {
		lines = append(lines, op.description)
	}
	for _, h := range op.optionHeaders {
		lines = append(lines, fmt.Sprintf("Optional header `%s`, sent per call in `options.headers`.", h.name))
		if h.description != "" {
			lines = append(lines, h.description)
		}
	}
	meta := fmt.Sprintf("`%s %s` — operationId `%s`, auth: %s", op.httpMethod, op.path, op.operationId, op.auth)
	lines = append(lines, meta)
	if op.deprecated {
		lines = append(lines, "@deprecated")
	}
	return lines
}

func (g *generator) generate() ([]byte, []byte, error) {
	ops, err := g.operations()
	if err != nil {
		return nil, nil, err
	}
	g.operationCount = len(ops)

	/*
	 * openapi.ts: component schemas + the Operations map
	 */
	var types strings.Builder
	g.header(&types)
	types.WriteString("// Component schemas are emitted under their spec names. The package exports\n")
	types.WriteString("// this module as the `OpenAPI` namespace (import type { OpenAPI } from\n")
	types.WriteString("// \"@urnetwork/sdk\"), so a spec name never collides with a hand-written or\n")
	types.WriteString("// Go-reflected type of the same name.\n\n")

	for _, p := range pairs(get(get(g.root, "components"), "schemas")) {
		if !g.schemaNames[p.key] {
			// nothing published reaches it
			continue
		}
		g.schemaCount += 1
		docComment(&types, "", str(get(p.value, "title")), str(get(p.value, "description")))
		if isPlainObject(p.value) {
			body, err := g.objectBody(p.value, "")
			if err != nil {
				return nil, nil, fmt.Errorf("schema %s: %w", p.key, err)
			}
			types.WriteString(fmt.Sprintf("export interface %s {\n%s}\n\n", p.key, body))
		} else {
			t, err := g.tsType(p.value, "")
			if err != nil {
				return nil, nil, fmt.Errorf("schema %s: %w", p.key, err)
			}
			types.WriteString(fmt.Sprintf("export type %s = %s;\n\n", p.key, t))
		}
	}

	types.WriteString("/**\n")
	types.WriteString(" * Every operation by client method name: its parameters (path, query and\n")
	types.WriteString(" * header, by their spec names), its request body and its success response.\n")
	types.WriteString(" * `never` marks an operation without parameters or without a body. A header\n")
	types.WriteString(" * the spec marks `x-request-option` is not a parameter here: it is sent per\n")
	types.WriteString(" * call in `options.headers`.\n")
	types.WriteString(" */\n")
	types.WriteString("export interface Operations {\n")
	for _, op := range ops {
		docComment(&types, "  ", fmt.Sprintf("`%s %s` — operationId `%s`", op.httpMethod, op.path, op.operationId))
		types.WriteString(fmt.Sprintf("  %s: {\n", op.name))
		if pt := op.paramsType(); pt != "" {
			types.WriteString(fmt.Sprintf("    params: %s;\n", pt))
		} else {
			types.WriteString("    params: never;\n")
		}
		if op.bodyType != "" {
			types.WriteString(fmt.Sprintf("    requestBody: %s;\n", op.bodyTS))
		} else {
			types.WriteString("    requestBody: never;\n")
		}
		types.WriteString(fmt.Sprintf("    response: %s;\n", op.responseTS))
		types.WriteString("  };\n")
	}
	types.WriteString("}\n\n")
	types.WriteString("export type OperationName = keyof Operations;\n")

	/*
	 * client.ts: one method per operation
	 */
	var client strings.Builder
	g.header(&client)
	client.WriteString("import type * as T from \"./openapi\";\n")
	client.WriteString("import {\n")
	client.WriteString("  URNetworkApiClientBase,\n")
	client.WriteString("  type URNetworkApiClientConfig,\n")
	client.WriteString("  type RequestOptions,\n")
	client.WriteString("} from \"../api_client\";\n\n")
	client.WriteString("/**\n")
	client.WriteString(" * The URnetwork api, one method per OpenAPI operation. Method names are the\n")
	client.WriteString(" * operationIds in camelCase. Arguments are positional: path/query/header\n")
	client.WriteString(" * params (when the operation has any), the request body (when it has one),\n")
	client.WriteString(" * then per-call RequestOptions. A header the spec marks `x-request-option`\n")
	client.WriteString(" * (the idempotency key) is not positional: send it in `options.headers`. A\n")
	client.WriteString(" * non-2xx response rejects with URNetworkApiError; a 2xx body that carries\n")
	client.WriteString(" * its own `error` field resolves.\n")
	client.WriteString(" */\n")
	client.WriteString("export class URNetworkApiClient extends URNetworkApiClientBase {\n")
	for i, op := range ops {
		if 0 < i {
			client.WriteString("\n")
		}
		docComment(&client, "  ", op.docLines()...)

		args := []string{}
		callParams := "undefined"
		callBody := "undefined"
		if 0 < len(op.params) {
			pType := fmt.Sprintf("T.Operations[%s][\"params\"]", jsonString(op.name))
			if op.paramsRequired() {
				args = append(args, "params: "+pType)
			} else {
				args = append(args, "params?: "+pType)
			}
			callParams = "params"
		}
		if op.bodyType != "" {
			bType := op.bodyTS
			if op.bodyInline || !identRe.MatchString(bType) {
				bType = fmt.Sprintf("T.Operations[%s][\"requestBody\"]", jsonString(op.name))
			} else if g.schemaNames[bType] {
				bType = "T." + bType
			}
			if op.bodyRequired {
				args = append(args, "body: "+bType)
			} else {
				args = append(args, "body?: "+bType)
			}
			callBody = "body"
		}
		args = append(args, "options?: RequestOptions")

		rType := op.responseTS
		if op.responseInline || !identRe.MatchString(rType) {
			rType = fmt.Sprintf("T.Operations[%s][\"response\"]", jsonString(op.name))
		} else if g.schemaNames[rType] {
			rType = "T." + rType
		}

		meta := []string{
			"id: " + jsonString(op.operationId),
			"method: " + jsonString(op.httpMethod),
			"path: " + jsonString(op.path),
			"auth: " + jsonString(op.auth),
		}
		if op.bodyType != "" {
			meta = append(meta, "body: "+jsonString(op.bodyType))
		}
		meta = append(meta, "response: "+jsonString(op.responseType))
		// path param names are read from the path template at runtime
		for _, in := range []string{"query", "header"} {
			names := []string{}
			for _, p := range op.params {
				if p.in == in {
					names = append(names, jsonString(p.name))
				}
			}
			if 0 < len(names) {
				meta = append(meta, in+": ["+strings.Join(names, ", ")+"]")
			}
		}

		client.WriteString(fmt.Sprintf("  %s(%s): Promise<%s> {\n", op.name, strings.Join(args, ", "), rType))
		client.WriteString(fmt.Sprintf("    return this.call<%s>(\n", rType))
		client.WriteString("      { " + strings.Join(meta, ", ") + " },\n")
		client.WriteString(fmt.Sprintf("      %s,\n      %s,\n      options,\n    );\n", callParams, callBody))
		client.WriteString("  }\n")
	}
	client.WriteString("}\n\n")
	client.WriteString("/** Create a client for the URnetwork api (see URNetworkApiClientConfig). */\n")
	client.WriteString("export function createURNetworkApiClient(\n  config?: URNetworkApiClientConfig,\n): URNetworkApiClient {\n")
	client.WriteString("  return new URNetworkApiClient(config);\n}\n\n")
	client.WriteString(fmt.Sprintf("/** The specs the client was generated from: the version of the first, and the sha256 of both, one after the other. */\nexport const OPENAPI_SPEC_VERSION = %s;\n", jsonString(g.specVersion)))
	client.WriteString(fmt.Sprintf("export const OPENAPI_SPEC_SHA256 = %s;\n", jsonString(g.specSha)))

	return []byte(types.String()), []byte(client.String()), nil
}
