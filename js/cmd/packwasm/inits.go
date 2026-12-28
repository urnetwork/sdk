package main

// Leaves out what the files of one package do at the program's start, but for those that a program needs. The core's root
// registers each of its features in an init function, and so a program that uses one of them has them all: sidecar-store.wasm
// has 23,000 functions without the others' and 67,000 with them. The build gets a copy of each such file, by an overlay,
// in which init is named _: Go checks a function of that name and compiles nothing of it.
//
// A registration that is missing shows only where it would have been read. So a file that is left out may not register with
// what a kept one registers with: a new rule of the config log, say, in a file whose name the list doesn't know. That build
// fails and names both. Go takes no overlay for files in its module cache, where a release has the module: that build
// reaches the module through a link to it, which a copy of go.mod names.

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Whose init functions stay.
type keptInits struct {
	// the module, whose root package it is about. A release adds a version to its path
	modulePath string
	// patterns of the files' names (path.Match), with ! before one that is left out though another names it. !* alone keeps
	// none, for a program that needs nothing of what the package registers
	patterns []string
}

func parseKeptInits(value string) (*keptInits, error) {
	modulePath, patterns, ok := strings.Cut(value, "=")
	if !ok || modulePath == "" || patterns == "" {
		return nil, fmt.Errorf("%q isn't a module and the files whose inits stay, <module>=<pattern>[,<pattern>]", value)
	}
	kept := &keptInits{modulePath: modulePath, patterns: strings.Split(patterns, ",")}
	for _, pattern := range kept.patterns {
		if _, err := path.Match(strings.TrimPrefix(pattern, "!"), ""); err != nil {
			return nil, fmt.Errorf("%q: %w", pattern, err)
		}
	}
	return kept, nil
}

func (self *keptInits) keeps(name string) bool {
	keeps := false
	for _, pattern := range self.patterns {
		excluded, isExclusion := strings.CutPrefix(pattern, "!")
		matches, _ := path.Match(excluded, name)
		if matches && isExclusion {
			return false
		}
		keeps = keeps || matches
	}
	return keeps
}

// The init functions of a file, and the functions of the package that they call at the start.
type fileInits struct {
	// where each one's name stands in the file
	offsets []int
	callees []string
}

func readFileInits(name string, source []byte) (*fileInits, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, name, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	inits := &fileInits{}
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Recv != nil || function.Name.Name != "init" {
			continue
		}
		inits.offsets = append(inits.offsets, files.Position(function.Name.Pos()).Offset)
		ast.Inspect(function.Body, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.FuncLit:
				// what is registered runs later
				return false
			case *ast.ExprStmt:
				if call, ok := typed.X.(*ast.CallExpr); ok {
					if callee, ok := call.Fun.(*ast.Ident); ok {
						inits.callees = append(inits.callees, callee.Name)
					}
				}
			}
			return true
		})
	}
	return inits, nil
}

// The source with each init named _.
func (self *fileInits) leftOut(source []byte) []byte {
	out := []byte{}
	from := 0
	for _, offset := range self.offsets {
		out = append(append(out, source[from:offset]...), '_')
		from = offset + len("init")
	}
	return append(out, source[from:]...)
}

// Writes a copy of each file of sourceDirectory whose inits go to directory, and answers the copies by the files' names.
func (self *keptInits) leaveOut(sourceDirectory string, directory string) (map[string]string, error) {
	entries, err := os.ReadDir(sourceDirectory)
	if err != nil {
		return nil, err
	}
	keptBy, leftBy := map[string]string{}, map[string]string{}
	copies := map[string]string{}
	keptCount := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(filepath.Join(sourceDirectory, name))
		if err != nil {
			return nil, err
		}
		inits, err := readFileInits(name, source)
		if err != nil {
			return nil, err
		}
		if len(inits.offsets) == 0 {
			continue
		}
		by := leftBy
		if self.keeps(name) {
			by = keptBy
			keptCount += 1
		} else {
			copies[name] = filepath.Join(directory, name)
			if err := os.WriteFile(copies[name], inits.leftOut(source), 0o644); err != nil {
				return nil, err
			}
		}
		for _, callee := range inits.callees {
			by[callee] = name
		}
	}
	if len(copies) == 0 || (keptCount == 0) != slices.Equal(self.patterns, []string{"!*"}) {
		return nil, fmt.Errorf("the patterns don't fit the package: %d files with inits go and %d stay", len(copies), keptCount)
	}
	for callee, name := range leftBy {
		if keptName, ok := keptBy[callee]; ok {
			return nil, fmt.Errorf("%s registers with %s, as %s does, and is left out: name it among the files that stay", name, callee, keptName)
		}
	}
	return copies, nil
}

// Where the module's source is, by its path in the main module's go.mod.
func (self *keptInits) source() (modulePath string, directory string, err error) {
	output, err := exec.Command(goCommand(), "mod", "edit", "-json").Output()
	if err != nil {
		return "", "", fmt.Errorf("go mod edit: %w", err)
	}
	mainModule := struct{ Require []struct{ Path string } }{}
	if err := json.Unmarshal(output, &mainModule); err != nil {
		return "", "", err
	}
	modulePattern := regexp.MustCompile(`^` + regexp.QuoteMeta(self.modulePath) + `(/v[0-9]+)?$`)
	for _, required := range mainModule.Require {
		if modulePattern.MatchString(required.Path) {
			modulePath = required.Path
		}
	}
	if modulePath == "" {
		return "", "", fmt.Errorf("go.mod requires no %s", self.modulePath)
	}
	output, err = exec.Command(goCommand(), "list", "-m", "-f", "{{.Dir}}", modulePath).Output()
	if err != nil {
		return "", "", fmt.Errorf("go list -m %s: %w", modulePath, err)
	}
	if directory = strings.TrimSpace(string(output)); directory == "" {
		return "", "", fmt.Errorf("the source of %s isn't here: go mod download", modulePath)
	}
	return modulePath, directory, nil
}

// Writes the overlay for a build without those inits into directory, which the build has to outlive. It also replaces what
// the overlay at otherPath does, empty for none. Answers its path, and args, which are go build's, with what else it needs.
func (self *keptInits) overlay(directory string, otherPath string, args []string) (string, []string, error) {
	directory, err := filepath.Abs(directory)
	if err != nil {
		return "", nil, err
	}
	overlay := struct{ Replace map[string]string }{}
	if otherPath != "" {
		data, err := os.ReadFile(otherPath)
		if err != nil {
			return "", nil, err
		}
		if err := json.Unmarshal(data, &overlay); err != nil {
			return "", nil, fmt.Errorf("%s: %w", otherPath, err)
		}
	}
	if overlay.Replace == nil {
		overlay.Replace = map[string]string{}
	}
	modulePath, sourceDirectory, err := self.source()
	if err != nil {
		return "", nil, err
	}
	output, err := exec.Command(goCommand(), "env", "GOMODCACHE").Output()
	if err != nil {
		return "", nil, fmt.Errorf("go env: %w", err)
	}
	if strings.HasPrefix(sourceDirectory, strings.TrimSpace(string(output))+string(filepath.Separator)) {
		if sourceDirectory, args, err = linkModule(directory, modulePath, sourceDirectory, args); err != nil {
			return "", nil, err
		}
	}
	copiesDirectory := filepath.Join(directory, "inits")
	if err := os.Mkdir(copiesDirectory, 0o755); err != nil {
		return "", nil, err
	}
	copies, err := self.leaveOut(sourceDirectory, copiesDirectory)
	if err != nil {
		return "", nil, err
	}
	for name, copyPath := range copies {
		overlay.Replace[filepath.Join(sourceDirectory, name)] = copyPath
	}
	data, err := json.MarshalIndent(overlay, "", "\t")
	if err != nil {
		return "", nil, err
	}
	overlayPath := filepath.Join(directory, "inits.json")
	return overlayPath, args, os.WriteFile(overlayPath, append(data, '\n'), 0o644)
}

// Has go build reach a module through a link in directory. Answers the link, and args with a go.mod that names it.
func linkModule(directory string, modulePath string, sourceDirectory string, args []string) (string, []string, error) {
	output, err := exec.Command(goCommand(), "env", "GOMOD").Output()
	if err != nil {
		return "", nil, fmt.Errorf("go env: %w", err)
	}
	mainDirectory := filepath.Dir(strings.TrimSpace(string(output)))
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(mainDirectory, name))
		if errors.Is(err, os.ErrNotExist) && name == "go.sum" {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(filepath.Join(directory, name), data, 0o644); err != nil {
			return "", nil, err
		}
	}
	link, modPath := filepath.Join(directory, "module"), filepath.Join(directory, "go.mod")
	if err := os.Symlink(sourceDirectory, link); err != nil {
		return "", nil, err
	}
	if output, err := exec.Command(goCommand(), "mod", "edit", "-replace="+modulePath+"="+link, modPath).CombinedOutput(); err != nil {
		return "", nil, fmt.Errorf("go mod edit: %w: %s", err, output)
	}
	return link, slices.Concat([]string{"-modfile=" + modPath}, args), nil
}
