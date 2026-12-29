package bindingscan

// android_state.go -- the Android app's state holders whose value's equals is
// blind, read from its Kotlin sources as text.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// One state holder of the app whose value's equals is blind.
type AndroidFinding struct {
	// "path|type": the source's path from the source root, and the type as
	// written or as its constructor call says; what an allowlist names
	Key string
	// the holder, and the path to what its value's equals cannot tell apart
	Detail string
}

// "path|type: holder, path".
func (self AndroidFinding) String() string {
	return self.Key + ": " + self.Detail
}

// One Kotlin source of the app.
type androidSource struct {
	path    string
	source  string
	imports map[string]bool
}

// The app's state holders: Compose's mutableStateOf and Kotlin's state flows,
// with the type as written or as its constructor call says.
var androidStateHolder = regexp.MustCompile(`\b(mutableStateOf|MutableStateFlow|StateFlow)\s*(<)?`)

// Each state holder of the app's sources under the source root (an Android
// module's src, whose directories are its source sets) whose value's equals is
// blind under the types, in the order of the sources. The source sets of the
// tests are left out: they do not ship. A source root with no Kotlin source
// the app ships is an error, since a scan of nothing proves nothing.
func AndroidBlindState(types *Types, sourceRoot string) ([]AndroidFinding, error) {
	// a root that is a link is walked as the directory it names
	walkRoot, err := filepath.EvalSymlinks(sourceRoot)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(walkRoot)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", sourceRoot)
	}
	sources := []*androidSource{}
	sdkImport := regexp.MustCompile(`(?m)^import com\.bringyour\.sdk\.([A-Za-z0-9_]+)\s*$`)
	// block comments, and line comments that are the whole line
	comments := regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^[ \t]*//[^\n]*)`)
	err = filepath.WalkDir(walkRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(walkRoot, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			// the source sets the app builds from; the tests' do not ship
			sourceSet := strings.Split(relative, "/")[0]
			if strings.HasPrefix(sourceSet, "test") || strings.HasPrefix(sourceSet, "androidTest") || sourceSet == "acceptanceShared" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".kt") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source := &androidSource{path: relative, source: comments.ReplaceAllString(string(content), ""), imports: map[string]bool{}}
		for _, match := range sdkImport.FindAllStringSubmatch(source.source, -1) {
			source.imports[match[1]] = true
		}
		sources = append(sources, source)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("no Kotlin source the app ships under %s", sourceRoot)
	}

	// the data classes, whose equals is their properties'
	type dataClass struct {
		source     *androidSource
		properties []string
	}
	dataClasses := map[string]*dataClass{}
	dataClassDecl := regexp.MustCompile(`\bdata class ([A-Za-z0-9_]+)\s*(?:<[^>]*>)?\s*(?:(?:private|internal)\s+)?(?:constructor\s*)?\(`)
	property := regexp.MustCompile(`^(?:@[A-Za-z.]+\s+)*(?:(?:private|internal|override)\s+)*(?:val|var)\s+[A-Za-z0-9_]+\s*:\s*(.+?)\s*(?:=.*)?$`)
	for _, source := range sources {
		for _, match := range dataClassDecl.FindAllStringSubmatchIndex(source.source, -1) {
			name := source.source[match[2]:match[3]]
			properties := []string{}
			for _, parameter := range kotlinSplitTopLevel(kotlinBracketed(source.source, match[1]-1, '(', ')')) {
				if found := property.FindStringSubmatch(strings.TrimSpace(parameter)); found != nil {
					properties = append(properties, found[1])
				}
			}
			dataClasses[name] = &dataClass{source: source, properties: properties}
		}
	}

	identifier := regexp.MustCompile(`(?:com\.bringyour\.sdk\.)?[A-Za-z_][A-Za-z0-9_.]*`)
	var blind func(typeText string, source *androidSource, seen map[string]bool) string
	blind = func(typeText string, source *androidSource, seen map[string]bool) string {
		for _, name := range identifier.FindAllString(typeText, -1) {
			sdkName, fullyNamed := strings.CutPrefix(name, "com.bringyour.sdk.")
			if fullyNamed || source.imports[sdkName] {
				if path := types.BlindPath(sdkName); path != "" {
					return path
				}
				continue
			}
			simple := name[strings.LastIndex(name, ".")+1:]
			if data := dataClasses[simple]; data != nil && !seen[simple] {
				seen[simple] = true
				for _, propertyType := range data.properties {
					if path := blind(propertyType, data.source, seen); path != "" {
						return simple + " > " + path
					}
				}
			}
		}
		return ""
	}
	constructorCall := regexp.MustCompile(`^([A-Z][A-Za-z0-9_.]*)\s*\(`)
	findings := []AndroidFinding{}
	for _, source := range sources {
		for _, match := range androidStateHolder.FindAllStringSubmatchIndex(source.source, -1) {
			holder := source.source[match[2]:match[3]]
			typeText := ""
			after := match[1]
			if match[4] >= 0 {
				typeText = kotlinBracketed(source.source, match[4], '<', '>')
				after = match[4] + len(typeText) + 2
			}
			arguments := ""
			if rest := strings.TrimLeft(source.source[after:], " \t"); strings.HasPrefix(rest, "(") {
				arguments = kotlinBracketed(source.source, after+strings.Index(source.source[after:], "("), '(', ')')
			}
			if holder == "mutableStateOf" && strings.Contains(arguments, "Policy()") {
				// a policy of its own decides what a change is
				continue
			}
			if typeText == "" {
				if call := constructorCall.FindStringSubmatch(strings.TrimSpace(arguments)); call != nil {
					typeText = call[1]
				}
			}
			if typeText == "" {
				continue
			}
			if path := blind(typeText, source, map[string]bool{}); path != "" {
				findings = append(findings, AndroidFinding{Key: source.path + "|" + typeText, Detail: holder + ", " + path})
			}
		}
	}
	return findings, nil
}

// The text between the bracket at open and the one that closes it.
func kotlinBracketed(source string, open int, opening byte, closing byte) string {
	depth := 0
	for i := open; i < len(source); i += 1 {
		switch source[i] {
		case opening:
			depth += 1
		case closing:
			depth -= 1
			if depth == 0 {
				return source[open+1 : i]
			}
		}
	}
	return ""
}

// Splits at the commas outside every bracket.
func kotlinSplitTopLevel(text string) []string {
	parts := []string{}
	depth := 0
	start := 0
	for i := 0; i < len(text); i += 1 {
		switch text[i] {
		case '(', '<', '[', '{':
			depth += 1
		case ')', '>', ']', '}':
			depth -= 1
		case ',':
			if depth == 0 {
				parts = append(parts, text[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, text[start:])
}
