//go:build !js

// Every component a Sidecar can have, and what ur.io's page Worker does about each (sidecar DESIGN.md §18.8). A browser
// alone has to do what an app does, and a component that the apps or ur daemon run and the page forgets fails silently:
// the page never learned its network's label that way, and no mail could be read in it. So each component of the core, of
// ur's and of the apps' stands here once, with the page's file that adds it, or with why the page has none. A new one
// fails this test until it does.

package main

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the page does about one component: file, a file of this directory that adds or starts it, and by what words; or core,
// why every Sidecar of the core has it, the page's among them; or none, why the page has none.
type pageComponentPlace struct {
	file  string
	words string
	core  string
	none  string
}

var pageComponentPlaces = map[string]pageComponentPlace{
	// the page adds or starts these
	"sidecar.dnsComponent":                 {file: "network_label_js.go", words: "NewDnsComponent()"},
	"sidecar.networkLabelRefreshComponent": {file: "network_label_js.go", words: "NewNetworkLabelRefreshComponent("},
	"sidecar.MailClient":                   {file: "mail_js.go", words: "local.Mail()"},
	"sidecar.HarnessComponent":             {file: "harness_js.go", words: "local.Harness()"},
	"sidecar.PageConnect":                  {file: "connect_js.go", words: "NewPageConnect("},
	"sidecar.SocketComponent":              {file: "sockets_js.go", words: "NewSocketComponent("},
	"sidecar.directoryRolesComponent":      {file: "directory_roles_js.go", words: "NewDirectoryRolesComponent("},

	// the core attaches these itself, on every host
	"sidecar.SidecarConfigFollower": {core: "the member replica's follower"},
	"sidecar.EvsComponent":          {core: "the member replica's, of a page that is a full device"},
	"sidecar.storageComponent":      {core: "every host has it (§5.4)"},
	"sidecar.recordComponent":       {core: "with the record's first use"},
	"sidecar.directoryComponent":    {core: "with the directory's first use"},
	"sidecar.computeHintComponent":  {core: "with the compute client"},
	"sidecar.supportHintComponent":  {core: "with the support client"},
	"sidecar.pageStoreHints":        {core: "beside the member replica's follower, for a store that the network's devices hold"},
	"sidecar.gitHostDeviceServer":   {core: "with the compute components, on every device that has its person's SSH keys for agents"},

	// the page has none of these
	"sidecar.nativeStoreHeadCheck":     {none: "PageConnect holds the page's witness"},
	"sidecar.TlsComponent":             {none: "a page serves no name, so it holds no certificate"},
	"cli.urDesktopTls":                 {none: "a page serves no name, so it holds no certificate"},
	"sidecar.dnsWatchComponent":        {none: "it watches the names a device publishes, and a page publishes none"},
	"sidecar.BridgeComponent":          {none: "a page has no LAN to bridge"},
	"sidecar.BridgeDiscoveryComponent": {none: "a page has no LAN to look on"},
	"sidecar.ListenersAskServer":       {none: "a page runs no app that listens"},
	"sidecar.ExitAddressesComponent":   {none: "a page gives nobody an exit"},
	"sidecar.SearchRemoteClient":       {none: "a page never asks another device to search (sidecar_search.go)"},
	"sidecar.searchServeComponent":     {none: "a page answers no other device's search"},
	"sidecar.enclaveIndexerHost":       {none: "it runs in the cloud indexer"},
	"sidecar.EnclaveEvidenceServer":    {none: "it runs in a cloud computer"},
	"sidecar.EnclaveSettingsServer":    {none: "it runs in a cloud computer"},
	"sidecar.daemonEnclaveKeeper":      {none: "it runs in a cloud computer"},
	"sidecar.EnclaveStoreOpener":       {none: "it runs in a cloud computer"},
	"sidecar.AssistantServer":          {none: "a computer that stays on serves other companies' assistants; ur.io only lets them in"},
	"sidecar.SidecarScimSigner":        {none: "a Team's indexer signs, which is always on and so never an app (§7.6)"},
	"sidecar.ProgramShareServer":       {none: "ur.io serves no share (DESIGN-COMPUTE §29.10); ur daemon serves them"},
	"sidecar.programScheduleComponent": {none: "ur.io runs no schedule (DESIGN-COMPUTE §29.11); a device that stays on does"},
	"cli.urNetworkClientsComponent":    {none: "it holds ur daemon's clients of evs, gkm and the config log, which the page's member replica holds"},
}

// The components a package's own files declare, by package and type: each type with a method Attach(*SidecarEnv) error.
func declaredSidecarComponents(t *testing.T, name string, directory string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no files of %s in %s: %v", name, directory, err)
	}
	components := []string{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			method, ok := declaration.(*ast.FuncDecl)
			if !ok || method.Recv == nil || method.Name.Name != "Attach" || len(method.Type.Params.List) != 1 {
				continue
			}
			parameter, ok := method.Type.Params.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			env := parameter.X
			if selector, ok := env.(*ast.SelectorExpr); ok {
				env = selector.Sel
			}
			if identifier, ok := env.(*ast.Ident); !ok || identifier.Name != "SidecarEnv" {
				continue
			}
			receiver := method.Recv.List[0].Type
			if pointer, ok := receiver.(*ast.StarExpr); ok {
				receiver = pointer.X
			}
			if identifier, ok := receiver.(*ast.Ident); ok {
				components = append(components, name+"."+identifier.Name)
			}
		}
	}
	return components
}

func TestPageHasAPlaceForEveryComponent(t *testing.T) {
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	core, err := build.Import("github.com/urnetwork/sidecar", directory, build.FindOnly)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for name, folder := range map[string]string{
		"sidecar":       core.Dir,
		"cli":           filepath.Join(core.Dir, "cli"),
		"sdk":           filepath.Join(directory, "..", "..", ".."),
		"sidecarworker": filepath.Join(directory, "..", "..", "sidecarworker"),
		"main":          directory,
	} {
		for _, component := range declaredSidecarComponents(t, name, folder) {
			declared[component] = true
			place, ok := pageComponentPlaces[component]
			if !ok {
				t.Errorf("%s is new: add it to the page Worker, or say here why a browser needs none", component)
				continue
			}
			ways := 0
			for _, way := range []string{place.file, place.core, place.none} {
				if way != "" {
					ways += 1
				}
			}
			if ways != 1 {
				t.Errorf("%s has %d places, want one", component, ways)
			}
			if place.file == "" {
				continue
			}
			source, err := os.ReadFile(filepath.Join(directory, place.file))
			if err != nil {
				t.Error(err)
			} else if place.words == "" || !strings.Contains(string(source), place.words) {
				t.Errorf("%s no longer adds %s by %q", place.file, component, place.words)
			}
		}
	}
	if len(declared) < 20 {
		t.Fatalf("only %d components found, so the search is broken", len(declared))
	}
	for component := range pageComponentPlaces {
		if !declared[component] {
			t.Errorf("%s is gone: take it off the list", component)
		}
	}
}
