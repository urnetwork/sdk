package sdk

// binding_names_guard_test.go -- no exported name becomes one that a language
// of the apps' bindings cannot declare.
//
// gobind lowers a name's first letters: a struct's field becomes a property in
// Objective-C and a getter in Java, a method a method in both, a parameter a
// parameter. It adds an underscore to some reserved words and leaves the rest,
// so a field named Default became `@property NSString* default`, and the whole
// Apple framework stopped compiling (SidecarMentorSnapshot, 2026-12-23).

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
	"unicode"
)

func bindingWords(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

var (
	// What no property and no parameter can be called with Foundation imported,
	// and gobind leaves as it is. Each was compiled alone with clang; a method
	// can have these names.
	bindingObjcReserved = bindingWords(`auto break case continue default do else enum extern for goto if inline register
		restrict return sizeof static struct switch typedef union while asm typeof`)

	// what Foundation has as a macro, so nothing at all can be called it, checked
	// in the same way
	bindingObjcMacros = bindingWords("errno false true")

	// What every Objective-C object does without being told anything more. ARC
	// refuses to have one of the first five written, and Swift reads NSObject's
	// zone in place of the package's. With a parameter it is another method.
	bindingObjcObject = bindingWords("release retain autorelease retainCount dealloc zone")

	// what gobind itself puts an underscore after (x/mobile's genobjc.go and
	// genjava.go)
	bindingObjcRenamed = bindingWords(`bool bycopy byref char const double float id in init inout int long nil oneway out
		self short signed super unsigned void volatile`)
	bindingJavaRenamed = bindingWords(`abstract assert boolean break byte case catch char class const continue default do
		double else enum extends final finally float for goto if implements import instanceof int interface long native
		new package private protected public return short static strictfp super switch synchronized this throw throws
		transient try void volatile while false null true`)

	// Methods that every Java object has. With other parameters some would
	// compile (notify(String)), and are refused too: they read as Java's own.
	bindingJavaObject = bindingWords("getClass hashCode notify notifyAll wait")

	// what Kotlin takes only between backticks
	bindingKotlinHard = bindingWords(`as break class continue do else false for fun if in interface is null object package
		return super this throw true try typealias typeof val var when while`)
)

// A name as gobind writes it: its leading capitals lowered, but for the last of
// several, which begins the next word (OSName, osName).
func bindingLowerFirst(name string) string {
	runes := []rune(name)
	for i, r := range runes {
		if !unicode.IsUpper(r) {
			if 1 < i {
				runes[i-1] = unicode.ToUpper(runes[i-1])
			}
			break
		}
		runes[i] = unicode.ToLower(r)
	}
	return string(runes)
}

// Why a name cannot be bound, or "", and where it is only awkward to use. A
// field, and a method without parameters, is a bare name.
func bindingNameFault(kind string, name string, isBare bool) (fault string, awkward string) {
	lower := bindingLowerFirst(name)
	switch {
	case isBare && bindingObjcObject[lower]:
		return "Objective-C's NSObject has " + lower, ""
	case bindingObjcMacros[lower] || kind != "method" && bindingObjcReserved[lower]:
		return "Objective-C cannot declare " + lower, ""
	case kind == "field" && lower == "class":
		return "Java cannot declare getClass", ""
	case kind == "method" && bindingJavaObject[lower]:
		return "Java's Object has " + lower, ""
	case kind == "parameter":
		return "", ""
	case bindingObjcRenamed[lower]:
		return "", lower + "_ in Objective-C and Swift"
	case kind == "method" && bindingJavaRenamed[lower]:
		return "", lower + "_ in Java and Kotlin"
	case bindingKotlinHard[lower]:
		return "", "`" + lower + "` in Kotlin"
	}
	return "", ""
}

type bindingName struct {
	kind string
	// what holds it, and where
	owner  string
	name   string
	isBare bool
}

// Every name of the package that gobind can bind for a phone.
func readBindingNames(t *testing.T, directory string) []bindingName {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	bound := func(name string) bool {
		for _, system := range []string{"ios", "android"} {
			context := build.Default
			context.GOOS, context.GOARCH, context.CgoEnabled = system, "arm64", true
			context.BuildTags = []string{"sdk_mobile_bind"}
			if match, err := context.MatchFile(directory, name); err != nil {
				t.Fatal(err)
			} else if match {
				return true
			}
		}
		return false
	}
	names := []bindingName{}
	add := func(kind string, owner string, fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, field := range fields.List {
			for _, name := range field.Names {
				function, isFunction := field.Type.(*ast.FuncType)
				if kind == "parameter" || name.IsExported() {
					isBare := kind == "field" || kind == "method" && isFunction && function.Params.NumFields() == 0
					names = append(names, bindingName{kind: kind, owner: owner, name: name.Name, isBare: isBare})
				}
				if isFunction && kind == "method" && name.IsExported() {
					for _, parameter := range function.Params.List {
						for _, name := range parameter.Names {
							names = append(names, bindingName{kind: "parameter", owner: owner + "." + field.Names[0].Name, name: name.Name})
						}
					}
				}
			}
		}
	}
	fileSet := token.NewFileSet()
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") || !bound(entry.Name()) {
			continue
		}
		file, err := parser.ParseFile(fileSet, directory+"/"+entry.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					typeSpec, ok := spec.(*ast.TypeSpec)
					if !ok || !typeSpec.Name.IsExported() {
						continue
					}
					switch one := typeSpec.Type.(type) {
					case *ast.StructType:
						add("field", typeSpec.Name.Name, one.Fields)
					case *ast.InterfaceType:
						add("method", typeSpec.Name.Name, one.Methods)
					}
				}
			case *ast.FuncDecl:
				if !decl.Name.IsExported() {
					continue
				}
				owner := ""
				if decl.Recv != nil {
					receiver := decl.Recv.List[0].Type
					if star, ok := receiver.(*ast.StarExpr); ok {
						receiver = star.X
					}
					ident, ok := receiver.(*ast.Ident)
					if !ok || !ident.IsExported() {
						continue
					}
					owner = ident.Name
					names = append(names, bindingName{kind: "method", owner: owner, name: decl.Name.Name, isBare: decl.Type.Params.NumFields() == 0})
				}
				add("parameter", strings.TrimPrefix(owner+"."+decl.Name.Name, "."), decl.Type.Params)
			}
		}
	}
	return names
}

func TestExportedNamesCanBeBound(t *testing.T) {
	names := readBindingNames(t, ".")
	if len(names) < 1000 {
		t.Fatalf("read only %d names; the scan is broken", len(names))
	}
	awkward := map[string]bool{}
	for _, one := range names {
		fault, reads := bindingNameFault(one.kind, one.name, one.isBare)
		if fault != "" {
			t.Errorf("the %s %s.%s cannot be bound: %s. Say more in its name, such as DefaultMentor", one.kind, one.owner, one.name, fault)
		} else if reads != "" {
			awkward[one.owner+"."+one.name+" is "+reads] = true
		}
	}
	lines := []string{}
	for line := range awkward {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	t.Logf("%d names; %d can be bound and read badly:\n%s", len(names), len(lines), strings.Join(lines, "\n"))
}

func TestBindingNameFaults(t *testing.T) {
	for name, lower := range map[string]string{"Default": "default", "Id": "id", "ID": "id", "OSName": "osName", "IsUrl": "isUrl", "A": "a", "": ""} {
		if got := bindingLowerFirst(name); got != lower {
			t.Errorf("%q is %q, not %q", name, got, lower)
		}
	}
	for _, test := range []struct {
		kind string
		name string
		can  bool
	}{
		{"field", "Default", false}, {"field", "Register", false}, {"field", "Switch", false}, {"field", "Class", false},
		{"field", "Errno", false}, {"method", "True", false},
		{"parameter", "register", false}, {"parameter", "extern", false}, {"parameter", "id", true},
		{"field", "DefaultMentor", true}, {"field", "Id", true}, {"field", "Protocol", true}, {"field", "Object", true},
		{"method", "Continue", true}, {"method", "NotifyAll", false}, {"method", "NotifyMember", true},
	} {
		if fault, _ := bindingNameFault(test.kind, test.name, test.kind == "field"); (fault == "") != test.can {
			t.Errorf("the %s %s: %q", test.kind, test.name, fault)
		}
	}
	for _, name := range []string{"Release", "Zone", "RetainCount"} {
		if fault, _ := bindingNameFault("method", name, true); fault == "" {
			t.Errorf("%s without parameters is NSObject's", name)
		}
		if fault, _ := bindingNameFault("method", name, false); fault != "" {
			t.Errorf("%s with parameters: %q", name, fault)
		}
	}
}
