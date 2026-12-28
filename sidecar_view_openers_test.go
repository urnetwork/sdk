//go:build !ios_extension && !js

package sdk

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The product files of this package that a Sidecar's screens are built from, parsed.
func testSidecarSources(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fileSet := token.NewFileSet()
	packages, err := parser.ParseDir(fileSet, ".", func(info fs.FileInfo) bool {
		return strings.HasPrefix(info.Name(), "sidecar") && !strings.HasSuffix(info.Name(), "_test.go")
	}, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, parsed := range packages {
		for name, file := range parsed.Files {
			files[name] = file
		}
	}
	if len(files) == 0 {
		t.Skip("the package's sources are not here")
	}
	return fileSet, files
}

// why the private dialog has no ctx of a Sidecar's
const testPrivateInputDialogs = "it is opened with the requests that wait in memory, and reads and saves nothing of a storage"

// why a screen that a Sidecar's method opens has the method's ctx
const testGivenToItsMethod = "the method is given its Sidecar's ctx, which is checked where it is called"

// why a sheet of the key origin's has more than its Sidecar's ctx
const testKeySheets = "its Sidecar's ctx, with the sheet's own way to the person's passkey (owner decision 1449)"

var (
	testOpenerPattern = regexp.MustCompile(`^(newSidecar\w*ViewController|openSidecarKeptStorageViewController|openSidecarLinkThread)$`)
	// a Sidecar's methods that open a screen with the ctx that they are given
	testMethodOpenerPattern = regexp.MustCompile(`^(openGit|openProviderKeys)$`)
	// a Sidecar's own ctx, as its method or its support's has it. What tells of a failure is in it (sidecarViewFailureKey)
	testOwnerCtxPattern = regexp.MustCompile(`^(self\.ctx|self\.Support\(\)\.ctx\(\)|source\.support\.ctx\(\))$`)
	// the openers whose ctx is another, by file and argument, and why
	testOpenersOfAnotherContext = map[string]string{
		"sidecar_shell_keep_js.go api.ctx":                                                               "the extension's shell keep ends with the Api, and no Sidecar is behind it",
		"sidecar_connected_apps_view_api.go ctx":                                                         "the page of an Api alone, and no Sidecar is behind it",
		"sidecar_session_thread_source_link.go ownerCtx":                                                 "openSidecarLinkThread is given its Sidecar's ctx, which is checked where it is called",
		"sidecar_kept_storage_view_controller.go context.WithValue(ownerCtx, sidecarViewUserKey{}, nil)": "openSidecarKeptStorageViewController is given its owner's ctx, which is checked where it is called, and goes on without the person's keychain",
		"sidecar_human_input_host.go self.host.human":                                                    testPrivateInputDialogs,
		"sidecar_human_input_page_js.go newSidecarInputDialogsOf(self.ctx, nil)":                         testPrivateInputDialogs,
		"sidecar_human_input_page_js.go inputs.dialogs":                                                  testPrivateInputDialogs,
		"sidecar_git_view_controller.go ctx":                                                             testGivenToItsMethod,
		"sidecar_provider_keys_view_controller.go ctx":                                                   testGivenToItsMethod,
		"sidecar_git_sheet_js.go withSidecarFramePresence(self.ctx, self.pagePresence())":                testKeySheets,
		"sidecar_provider_keys_sheet_js.go withSidecarFramePresence(self.ctx, self.pagePresence())":      testKeySheets,
		"sidecar_team_join_kept.go api.ctx":                                                              "a Team is joined before any Sidecar runs, with the Api's calls and the app's own secret store",
		"sidecar_deleted_network_source.go ctx":                                                          "its Sidecar's ctx, without the person's keychain",
		"sidecar_deleted_network_daemon.go context.WithValue(self.ctx, sidecarViewUserKey{}, nil)":       "its daemon's ctx, without the person's keychain",
	}
)

// Every screen is opened with its Sidecar's ctx, so that a read or a save of it that fails can say that the storage is
// moving. A new opener that takes another ctx fails here.
func TestEveryScreenIsOpenedWithItsSidecarsContext(t *testing.T) {
	fileSet, files := testSidecarSources(t)
	openers := 0
	for name, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			var called *ast.Ident
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				if !testOpenerPattern.MatchString(fun.Name) {
					return true
				}
				called = fun
			case *ast.SelectorExpr:
				if !testMethodOpenerPattern.MatchString(fun.Sel.Name) {
					return true
				}
				called = fun.Sel
			default:
				return true
			}
			text := &strings.Builder{}
			if err := printer.Fprint(text, fileSet, call.Args[0]); err != nil {
				t.Fatal(err)
			}
			openers += 1
			if !testOwnerCtxPattern.MatchString(text.String()) && testOpenersOfAnotherContext[name+" "+text.String()] == "" {
				t.Errorf("%s: %s is opened with %s, not with its Sidecar's ctx", fileSet.Position(call.Pos()), called.Name, text)
			}
			return true
		})
	}
	if openers < 50 {
		t.Errorf("%d openers found", openers)
	}
}
