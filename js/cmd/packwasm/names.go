package main

// The names of a program's functions, as numbers or shorter. A name goes only into a stack that is printed, so a page can do
// without it: a number leads to it in the unpacked program (stack.go). A short name has the package's own name in place of its
// whole path, and no type arguments, which the runtime never shows. Where two functions would have the same name then, a number
// follows it, which leads to the whole name in the unpacked program:
//
//	github.com/urnetwork/connect.(*Client).Run.func1     connect.(*Client).Run.func1
//	slices.SortFunc[go.shape.[]string,go.shape.string]   slices.SortFunc[...]#4f3a1
//
// The names of the runtime are never changed: it compares some of its own to know where a stack begins and which frames it
// shows.

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// What becomes of the names.
type packedNameKind int

const (
	// as Go wrote them
	wholeNames packedNameKind = iota
	// without their package's path and type arguments
	shortNames
	// a number for each. Only the names that the runtime reads itself stay
	numberedNames
)

// What names begin with that the runtime compares (runtime/traceback.go, preempt.go and proc.go).
var runtimeNamePrefixes = []string{"runtime.", "internal/runtime/"}

// The other names it compares (runtime/stkframe.go, argMapInternal).
var runtimeNames = []string{"reflect.makeFuncStub", "reflect.methodValueCall"}

// The functions that Go makes to compare two values of a type, before the type's name.
const equalFunctionPrefix = "type:.eq."

var versionElement = regexp.MustCompile(`^v[0-9]+$`)

// One name of a program.
type functionName struct {
	// where it is first in the unpacked program's names
	offset int
	// whether a function that Go made has it. runtime.panicwrap reads the parts of such a name, "pkg.(*Type).Method"
	wrapper bool
}

// Every name of the program's functions, and of the calls that were inlined in them.
func (self *goTables) functionNames() map[string]*functionName {
	names := map[string]*functionName{}
	for _, functionAddress := range self.functionAddresses {
		for i, field := range self.nameFields(functionAddress) {
			offset := self.number(field, 4)
			if offset == 0 {
				continue
			}
			name := self.name(offset)
			if names[name] == nil {
				names[name] = &functionName{offset: offset}
			}
			names[name].offset = min(names[name].offset, offset)
			if i == 0 && self.number(functionAddress+goFunctionId, 1) == goFunctionIdWrapper {
				names[name].wrapper = true
			}
		}
	}
	return names
}

// A name as the runtime prints it (runtime.funcNameForPrint).
func printedName(name string) string {
	first, last := strings.IndexByte(name, '['), strings.LastIndexByte(name, ']')
	if first < 0 || last <= first {
		return name
	}
	return name[:first] + "[...]" + name[last+1:]
}

func isRuntimeName(name string) bool {
	return slices.Contains(runtimeNames, name) || slices.ContainsFunc(runtimeNamePrefixes, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

// A name without its package's path and type arguments. Go's own packages keep their paths.
func shortName(name string) string {
	if isRuntimeName(name) {
		return name
	}
	if typeName, ok := strings.CutPrefix(name, equalFunctionPrefix); ok {
		return equalFunctionPrefix + shortName(typeName)
	}
	name = printedName(name)
	elements := strings.Split(name, "/")
	if len(elements) == 1 || !strings.Contains(elements[0], ".") || strings.ContainsAny(elements[0], " (*{[") {
		return name
	}
	last := elements[len(elements)-1]
	packageName, _, _ := strings.Cut(last, ".")
	if versionElement.MatchString(packageName) || isRuntimeName(last) {
		return elements[len(elements)-2] + "/" + last
	}
	return last
}

// The digits of a number that stands for a name. A program has a hundred thousand of them, and three digits are enough.
const nameDigits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func nameNumber(number int) string {
	digits := []byte{nameDigits[number%len(nameDigits)]}
	for number /= len(nameDigits); 0 < number; number /= len(nameDigits) {
		digits = append(digits, nameDigits[number%len(nameDigits)])
	}
	slices.Reverse(digits)
	return string(digits)
}

// What each name becomes, no two the same. The numbers count the names in the unpacked program's order. A name whose short one is another's own, or that of two, has its number too.
func packedNames(names map[string]*functionName, kind packedNameKind) map[string]string {
	packed := map[string]string{}
	if kind == numberedNames {
		inOrder := slices.SortedFunc(maps.Keys(names), func(a string, b string) int {
			return names[a].offset - names[b].offset
		})
		for i, name := range inOrder {
			switch {
			case isRuntimeName(name):
				packed[name] = name
			case names[name].wrapper && strings.Contains(name, ".(*"):
				packed[name] = "f.(*f)." + nameNumber(i)
			default:
				packed[name] = "f." + nameNumber(i)
			}
		}
		return packed
	}
	counts := map[string]int{}
	for name := range names {
		counts[shortName(name)] += 1
	}
	for name, about := range names {
		short := shortName(name)
		if short != name && counts[short] != 1 {
			short = fmt.Sprintf("%s#%x", short, about.offset)
		}
		packed[name] = short
	}
	return packed
}
