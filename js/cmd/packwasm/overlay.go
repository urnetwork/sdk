package main

// One sort for all types, for the build of a page's program. slices.SortFunc is generic, so Go compiles the whole sort
// again for every type that is sorted: 110 times in ur.io's page Worker, 2.7 MB. The package sort has the same sort once,
// for two functions that compare and swap by index (sort.Slice), which Go's authors generate from the same template
// (sort/gen_sort_variants.go): it makes the same comparisons and the same swaps in the same order. The overlay lets
// SortFunc and SortStableFunc call that one, and swap as sort.Slice does, with one function for all types
// (internal/reflectlite's Swapper).
//
// And the runtime finds a function on wasm by its number. An address there begins with the function's number, and the linker
// numbers the functions one after another, without a gap (cmd/link/internal/ld/pcln.go). Go's own runtime.findfunc looks the
// number up nevertheless, in a table that takes a segment of the page's program for each function, and the memory 320 bytes
// for each: 28 MB in ur.io's page Worker, every page of them written at its start. The overlay's takes the number itself, so
// pack leaves the table out, once it has read that every function has its own number.
//
// It is for one build (build.go), and the installed Go isn't written to. The files are made from the installed Go's own,
// and where one of those isn't the file that was read here, there is no overlay and no build. Go takes no overlay for files
// in its module cache, where a Go lies that go.mod asked for and another one fetched: that one builds through a link to it.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The files that the overlay is made from, under Go's src, and what they hold in the Go that was read. Before another
// sum joins: the template still writes the same steps for slices/zsortanyfunc.go and sort/zsortfunc.go.
var sortSourceSums = map[string]string{
	"slices/sort.go":         "e6cd273b637e7dd2f547596c22e6236b92ae9b376f31ceb7b3c3269dd60a38df",
	"slices/zsortanyfunc.go": "50398783e085ac9cc1d7c6249ebe75a5cc4425dcdc6a4cc448ea6e7179126492",
	"sort/zsortfunc.go":      "35cdbcbc3a63372e12eebc815c249adfd420e9d783a99b0405998a7ccb00ac1a",
}

// The same for the runtime's file. Before another sum joins: findfunc still answers what stands at the place that a function's
// number has in ftab, moduledata.textOff still answers an address's number on wasm, and nothing else reads findfunctab.
var functionSourceSums = map[string]string{
	functionSourcePath: "50ce6d14b3885a8847086281a221ace995603c2b942e06c46935a15c0d66e17d",
}

const (
	overlayFileName = "overlay.json"
	// the file that the overlay adds to slices
	sharedSortFileName = "zsortshared.go"
	functionSourcePath = "runtime/symtab.go"
	// what a program has that was built with the overlay, whether or not its calls are inlined
	numberedFunctionName = "runtime.findfuncByNumber"
	// what a program has that was built without the overlay
	unsharedSortPrefix = "slices.pdqsortCmpFunc["
)

// The type that sort/zsortfunc.go works on, as sort/sort.go has it.
const sharedSortType = `
import "internal/reflectlite"

// The swap of sort.Slice, by the elements' type and not compiled for each.
func sharedSwapper(x any) func(i, j int) { return reflectlite.Swapper(x) }

// lessSwap is a pair of Less and Swap function for use with the
// auto-generated func-optimized variant of sort.go in
// zsortfunc.go.
type lessSwap struct {
	Less func(i, j int) bool
	Swap func(i, j int)
}
`

const sharedSortValue = `lessSwap{
		Less: func(i, j int) bool { return cmp(x[i], x[j]) < 0 },
		Swap: sharedSwapper(x),
	}`

// The lines of runtime.findfunc after which an address is a number on wasm, and what the overlay puts behind them.
const (
	functionOffsetLines = `	pcOff, ok := datap.textOff(pc)
	if !ok {
		return funcInfo{}
	}
`
	functionNumberLines = `	if GOARCH == "wasm" {
		return findfuncByNumber(datap, pcOff)
	}
`
	functionNumberFunction = `
// findfuncByNumber is findfunc for wasm, where pcOff is the function's number, counted as in ftab.
//
//go:nosplit
func findfuncByNumber(datap *moduledata, pcOff uint32) funcInfo {
	funcoff := datap.ftab[pcOff-datap.ftab[0].entryoff].funcoff
	return funcInfo{(*_func)(unsafe.Pointer(&datap.pclntable[funcoff])), datap}
}
`
)

// The Go that builds: the one that GO names, or the one in the path.
func goCommand() string {
	if command := os.Getenv("GO"); command != "" {
		return command
	}
	return "go"
}

// Replaces the one place where old stands.
func replaceOnce(text string, old string, new string) (string, error) {
	if count := strings.Count(text, old); count != 1 {
		return "", fmt.Errorf("%q stands %d times in the source, not once", old, count)
	}
	return strings.Replace(text, old, new, 1), nil
}

// Go's own files in sourceDirectory by their paths, each the one that was read here.
func goSources(sourceDirectory string, wantedSums map[string]string) (map[string]string, error) {
	sources := map[string]string{}
	for path, wantedSum := range wantedSums {
		data, err := os.ReadFile(filepath.Join(sourceDirectory, filepath.FromSlash(path)))
		if err != nil {
			return nil, err
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != wantedSum {
			return nil, fmt.Errorf("%s isn't the file that was read here. Read it, and what is said beside its sum in overlay.go, then change the sum", path)
		}
		sources[path] = string(data)
	}
	return sources, nil
}

// runtime/symtab.go in the overlay, made from Go's own in sourceDirectory.
func numberedFunctionFile(sourceDirectory string) (string, error) {
	sources, err := goSources(sourceDirectory, functionSourceSums)
	if err != nil {
		return "", err
	}
	file, err := replaceOnce(sources[functionSourcePath], functionOffsetLines, functionOffsetLines+functionNumberLines)
	return file + functionNumberFunction, err
}

// The files of slices in the overlay by their names there, made from Go's own in sourceDirectory.
func sharedSortFiles(sourceDirectory string) (map[string]string, error) {
	sources, err := goSources(sourceDirectory, sortSourceSums)
	if err != nil {
		return nil, err
	}
	sortFile, err := replaceOnce(sources["slices/sort.go"], "pdqsortCmpFunc(x, 0, n, bits.Len(uint(n)), cmp)",
		"pdqsort_func("+sharedSortValue+", 0, n, bits.Len(uint(n)))")
	if err != nil {
		return nil, err
	}
	sortFile, err = replaceOnce(sortFile, "stableCmpFunc(x, len(x), cmp)", "stable_func("+sharedSortValue+", len(x))")
	if err != nil {
		return nil, err
	}
	sharedFile, err := replaceOnce(sources["sort/zsortfunc.go"], "\npackage sort\n", "\npackage slices\n"+sharedSortType)
	if err != nil {
		return nil, err
	}
	return map[string]string{"sort.go": sortFile, sharedSortFileName: sharedFile}, nil
}

// The Go that builds with the overlay, and the overlay.
type goOverlay struct {
	goRoot string
	path   string
}

// Writes the overlay for the Go that builds into directory. It also replaces what the overlay at otherPath does, empty for
// none.
func newGoOverlay(directory string, otherPath string) (*goOverlay, error) {
	directory, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	output, err := exec.Command(goCommand(), "env", "-json", "GOROOT", "GOMODCACHE").Output()
	if err != nil {
		return nil, fmt.Errorf("go env: %w", err)
	}
	environment := map[string]string{}
	if err := json.Unmarshal(output, &environment); err != nil {
		return nil, err
	}
	goRoot := environment["GOROOT"]
	if strings.HasPrefix(goRoot, environment["GOMODCACHE"]+string(filepath.Separator)) {
		link := filepath.Join(directory, "go")
		if err := os.Symlink(goRoot, link); err != nil {
			return nil, err
		}
		goRoot = link
	}
	self := &goOverlay{goRoot: goRoot, path: filepath.Join(directory, overlayFileName)}

	overlay := struct{ Replace map[string]string }{}
	if otherPath != "" {
		data, err := os.ReadFile(otherPath)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &overlay); err != nil {
			return nil, fmt.Errorf("%s: %w", otherPath, err)
		}
	}
	if overlay.Replace == nil {
		overlay.Replace = map[string]string{}
	}
	files, err := sharedSortFiles(filepath.Join(goRoot, "src"))
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(goRoot, "src", "slices", sharedSortFileName)); !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("Go has a slices/%s of its own", sharedSortFileName)
	}
	functionFile, err := numberedFunctionFile(filepath.Join(goRoot, "src"))
	if err != nil {
		return nil, err
	}
	replaced := map[string]string{functionSourcePath: functionFile}
	for name, content := range files {
		replaced["slices/"+name] = content
	}
	for name, content := range replaced {
		path := filepath.Join(directory, strings.ReplaceAll(name, "/", "_"))
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return nil, err
		}
		overlay.Replace[filepath.Join(goRoot, "src", filepath.FromSlash(name))] = path
	}
	data, err := json.MarshalIndent(overlay, "", "\t")
	if err != nil {
		return nil, err
	}
	return self, os.WriteFile(self.path, append(data, '\n'), 0o644)
}

// A command of that Go, with environment beside the caller's: subcommand, the overlay, and args.
func (self *goOverlay) command(environment []string, subcommand string, args ...string) *exec.Cmd {
	command := exec.Command(filepath.Join(self.goRoot, "bin", "go"), append([]string{subcommand, "-overlay", self.path}, args...)...)
	// this Go and no other, also where go.mod asks for a newer one
	command.Env = append(append(os.Environ(), "GOROOT="+self.goRoot, "GOTOOLCHAIN=local"), environment...)
	return command
}
