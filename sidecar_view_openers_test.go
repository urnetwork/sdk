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

// the pages that the key origin's sheet has too
const (
	testSheetOpeners  = "openGit, openProviderKeys and openSecretSave are given their Sidecar's ctx, which is checked where they are called"
	testSheetCtx      = "withSidecarFramePresence(self.ctx, self.pagePresence())"
	testSheetOpenings = "its Sidecar's ctx, whose acts ask for the passkey in the sheet itself"
)

var (
	testOpenerPattern = regexp.MustCompile(`^(newSidecar\w*ViewController|openSidecarKeptStorageViewController|openSidecarLinkThread|openGit|openProviderKeys|openSecretSave)$`)
	// a Sidecar's own ctx, as its method or its support's has it. What tells of a failure is in it (sidecarViewFailureKey)
	testOwnerCtxPattern = regexp.MustCompile(`^(self\.ctx|self\.Support\(\)\.ctx\(\)|source\.support\.ctx\(\))$`)
	// the openers whose ctx is another, by file and argument, and why
	testOpenersOfAnotherContext = map[string]string{
		"sidecar_shell_keep_js.go api.ctx":                                                               "the extension's shell keep ends with the Api, and no Sidecar is behind it",
		"sidecar_connected_apps_view_api.go ctx":                                                         "the page of an Api alone, and no Sidecar is behind it",
		"sidecar_session_thread_source_link.go ownerCtx":                                                 "openSidecarLinkThread is given its Sidecar's ctx, which is checked where it is called",
		"sidecar_kept_storage_view_controller.go context.WithValue(ownerCtx, sidecarViewUserKey{}, nil)": "openSidecarKeptStorageViewController is given its owner's ctx, which is checked where it is called, and goes on without the person's keychain",
		"sidecar_human_input_host.go dialogs":                                                            testPrivateInputDialogs,
		"sidecar_human_input_page_js.go newSidecarInputDialogsOf(self.ctx, nil)":                         testPrivateInputDialogs,
		"sidecar_human_input_page_js.go inputs.dialogs":                                                  testPrivateInputDialogs,
		"sidecar_team_join_kept.go api.ctx":                                                              "joining a Team works before any Sidecar runs here, and ends with the Api",
		"sidecar_git_view_controller.go ctx":                                                             testSheetOpeners,
		"sidecar_provider_keys_view_controller.go ctx":                                                   testSheetOpeners,
		"sidecar_git_sheet_js.go " + testSheetCtx:                                                        testSheetOpenings,
		"sidecar_provider_keys_sheet_js.go " + testSheetCtx:                                              testSheetOpenings,
		"sidecar_secret_save_view_controller.go ctx":                                                     testSheetOpeners,
		"sidecar_secret_save_sheet_js.go " + testSheetCtx:                                                testSheetOpenings,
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
			called, ok := call.Fun.(*ast.Ident)
			if method, isMethod := call.Fun.(*ast.SelectorExpr); isMethod {
				called, ok = method.Sel, true
			}
			if !ok || !testOpenerPattern.MatchString(called.Name) {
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
