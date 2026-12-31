//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// What ur's daemon gives a network's core and an app's own core goes without, each with its reason. A person who has one app
// alone uses all of Sidecar (owner decision 1423), so whatever the daemon gives the core the app's host gives it too, or it
// stands here. Without the compute service's address, which only the daemon gave, no phone and no Mac could use a model of
// ours, a cloud computer or web search, and nothing failed.
var sidecarHostGoesWithout = map[string]string{
	// what the app's host gives by another call
	"set Fetch.AcceptLanguage":              "the app says its person's language as it learns it: SetDisclosureLocale",
	"set Log":                               "the core's own default, connect's log, is the app's",
	"set Evs.GitLocalOnly":                  "it keeps the git that the Linux app's daemon starts inside the person's VPN; an app's own core has no path of a git and starts none",
	"set TrustFirstUse":                     "OpenMemberReplica's follower trusts the first record as the daemon's does; the setting here is a cloud computer's",
	"call FollowConfig":                     "OpenMemberReplica follows the network",
	"call AddStoreListener":                 "the member replica points its own clients at a store that moved",
	"call FollowBridgeNameZones":            "followForwardingNameZones follows them, over an interface, and hands them to the VPN's program (sidecar_forward_setup.go)",
	"call InstallGroupRevokeEffects":        "OpenMemberReplica's replica installs it over its own group client",
	"call InstallNetworkRecovery":           "FollowConfig's connect half installs it for a member replica",
	"call InstallServiceEgressOverlay":      "InstallAppServiceOverlay installs it, over the core's own windows to the network's devices",
	"call InstallSidecarEgressExitDialer":   "InstallAppModelExits installs it, over the app's one link for models",
	"call InstallSshRoster":                 "InstallAppSshRoster",
	"call NewEnclaveSshDial":                "InstallAppSshRoster dials by the app's own link",
	"call SetInferLocalEngine":              "SetLocalInferenceHost gives the engine that the app holds",
	"call StartMail":                        "the mail component is the app's own registration (newSidecarMailComponent)",
	"component NewEvsComponent":             "the member replica attaches its own client (MemberReplica.EvsComponent)",
	"component NewBridgeComponent":          "a phone's or a Mac's packets go through its VPN, whose program has the forwarding role (device_sidecar_forward.go)",
	"component NewBridgeDiscoveryComponent": "it looks for routes and services beside a computer that stays up, which the bridge then offers",
	"call NewExitAddressesComponent":        "an app's own core serves no exit to the network, so nobody asks it for an exit's addresses",
	"call FollowDirectory":                  "OpenMemberReplica's follower hosts the directory for its person (SidecarConfigFollower.hostDirectory)",
	"call FollowAssistants":                 "mcp.ServeOwnAssistants calls it for a Mac's app (serveSidecarAssistants, owner decision 1648), and a phone, which is there only while its app is open, serves no outside assistant",

	// what an app has no use for
	"set LocalSettings.FirstPort":                                      "--port moves a daemon's local services; an app serves none on ports of the computer",
	"set Ingest.Scrub.Environment":                                     "an app is started by the system and not from a person's terminal, so no secret of theirs is in its environment",
	"set Connect.ClientStrategySettings.ConnectSettings.ProxySettings": "HTTPS_PROXY is a terminal's setting; an app has the network space's",
	"call RunScimSigner":                                               "a Team's directory removals are signed by the network's indexer, an ur that is always on (DESIGN-DETAILS, scim_signer)",
	"call StartEnclaveIndexer":                                         "a cloud computer's own daemon",
	"call NewCloudAwsAdapterOn":                                        "a command of ur; the app's pages have CloudSetup",
	"call NewCloudGcpAdapterOn":                                        "a command of ur; the app's pages have CloudSetup",
	"set LocalSettings.EgressOnly":                                     "a cloud computer's own daemon",
	"set Enclave.AlwaysOn":                                             "no service manager keeps an app running, so it keeps no enclave (DESIGN-COMPUTE §11.7)",
	"set Evs.GitLocalOnly":                                             "true for the daemon in the Linux app alone, which gets it: only Linux' VPN lets out the programs that the app starts, so their git may ask no remote (DESIGN §18.4). None of these cores starts the computer's git",
	"set Enclave.UnitInstalled":                                        "the service unit of ur's daemon, which only a keeper of an enclave asks about",
}

// What a phone goes without besides, and the settings that the page does.
var sidecarPhoneGoesWithout = map[string]string{
	"call SetFileFolderWatch": "a phone's app has no folders of a computer to watch, and reads its own when it comes to the front",
	// it is there only while its app is open, so nothing of it is opened to others (sidecar_names_own.go)
	"call RegisterEffectLookup": "a published port's request, and a phone gives no names to ports",
	"call ServeProgramShares":   "a phone answers nobody who opens a shared program; the person's computers do",
}

var sidecarPageGoesWithout = map[string]string{
	"set Connect.StorageEngines":  "the page's storage engine is a program of its own (sidecar-store.wasm, leg_page_store_js.go)",
	"set Infer.ComputeServiceUrl": "applyPageComputeUrl gives it, on a copy of the inference settings (leg_page_js.go)",
	"set Instance":                "its store in the browser names the instance (NewSidecarInstance, store_indexeddb.go)",
	"set Tls.CertsResource":       "a page serves no name, so it holds no certificate",
}

// That the host table fills the settings (SidecarHostList.ApplyServiceUrls).
const sidecarHostGivesTable = "the host table"

// The names in ur that stand for a command's own question and not for what a network's core runs with.
var sidecarHostGivesCall = regexp.MustCompile(`^(Install|Serve|Host|Run[A-Z]|Follow|SetInferLocalEngine$|SetFileFolderWatch$|SetLocal|SetSafetyClassifierHost$|Start|Add\w+Listener$|Register\w*(Lookup|HostKey)$|New\w+(Component|SshDial|SshBinding|AdapterOn)$)`)

// The defaults of some settings, by the name of the function that gives them.
var sidecarHostGivesDefaults = regexp.MustCompile(`(^|\.)[dD]efault\w*Settings$`)

// An agent of an app's own core that asks ur help of a command reads its text, as one on ur's daemon does.
func TestAnAppsAgentReadsUrsHelp(t *testing.T) {
	var harness *sidecar.HarnessSettings
	newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) { harness = settings.Harness },
	})
	usage := "ur mail list [--unread] [--alias <address>]"
	text := harness.CommandText([]string{"mail", "list"}, usage)
	if !strings.HasPrefix(text, "ur mail list: ") || !strings.Contains(text, "\n  --unread ") {
		t.Errorf("the help of %q in an app's run is %q", usage, text)
	}
}

func TestAnAppsCoreIsGivenWhatUrsDaemonGives(t *testing.T) {
	ur := sidecarHostGives(t, build.Default, filepath.Join("..", "sidecar", "cli"))
	table := sidecarHostTableSets(t)
	if len(table) < 9 || !table["set DnsUrl"] || !table["set Tls.CertsResource"] {
		t.Fatalf("CONTROL FAILED: the host table fills only %v", slices.Sorted(maps.Keys(table)))
	}
	if !ur[sidecarHostGivesTable] {
		t.Fatal("CONTROL FAILED: ur's daemon doesn't take the host table")
	}
	delete(ur, sidecarHostGivesTable)
	maps.Copy(ur, table)
	for _, control := range []string{"set Infer.ComputeServiceUrl", "set Connect.StorageEngines", "call NewSocketComponent", "component NewTlsComponent"} {
		if !ur[control] {
			t.Fatalf("CONTROL FAILED: %q isn't found in ur's daemon", control)
		}
	}
	legs := []struct {
		name        string
		goos, tag   string
		directories []string
		without     map[string]string
	}{
		{"a Mac's app", "darwin", "sdk_mobile_bind", []string{"."}, nil},
		{"Android's app", "android", "sdk_mobile_bind", []string{"."}, sidecarPhoneGoesWithout},
		{"an iPhone's app", "ios", "sdk_mobile_bind", []string{"."}, sidecarPhoneGoesWithout},
		// its components have a list of their own: js/cmd/sidecarwasm/page_components_list_test.go
		{"ur.io's page", "js", "sidecar_page", []string{".", filepath.Join("js", "cmd", "sidecarwasm")}, sidecarPageGoesWithout},
	}
	for _, leg := range legs {
		context := build.Default
		context.GOOS, context.GOARCH, context.BuildTags = leg.goos, "arm64", []string{leg.tag}
		if leg.goos == "js" {
			context.GOARCH = "wasm"
		}
		app := map[string]bool{}
		for _, directory := range leg.directories {
			maps.Copy(app, sidecarHostGives(t, context, directory))
		}
		without := maps.Clone(sidecarHostGoesWithout)
		maps.Copy(without, leg.without)
		for _, given := range slices.Sorted(maps.Keys(ur)) {
			if leg.goos == "js" && !strings.HasPrefix(given, "set ") {
				continue
			}
			reason, named := without[given]
			switch {
			case !app[given] && !named:
				t.Errorf("ur's daemon gives the core %q and %s doesn't: give it there too, or say here why the person misses nothing", given, leg.name)
			case app[given] && named:
				t.Errorf("%s gives the core %q now, so it must not stand here as missing: %q", leg.name, given, reason)
			}
		}
		for given := range leg.without {
			if !ur[given] {
				t.Errorf("%q stands here as missing in %s, and ur's daemon doesn't give it either", given, leg.name)
			}
		}
	}
	for given := range sidecarHostGoesWithout {
		if !ur[given] {
			t.Errorf("sidecarHostGoesWithout names %q, which ur's daemon doesn't give either", given)
		}
	}
}

// An agent in an app reads of a command what one of ur's daemon does: what it is for and its options, beside the usage line
// that it has there (sidecar DESIGN-COMPUTE.md section 7.11, CO-257).
func TestAnAppsAgentsReadTheHelpOfUrsCommands(t *testing.T) {
	var given func(command []string, usage string) string
	newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) { given = settings.Harness.CommandText },
	})
	if given == nil {
		t.Fatal("an app's agents have the usage lines alone")
	}
	said := given([]string{"mail", "list"}, "ur mail list [--unread] [--alias <address>]")
	if !strings.HasPrefix(said, "ur mail list: ") || !strings.Contains(said, "Usage:\n  ur mail list [--unread] [--alias=<address>]\n") || !strings.Contains(said, "\n  --unread ") {
		t.Errorf("the help of ur mail list:\n%s", said)
	}
	if said := given([]string{"no", "such"}, "ur no such"); said != "" {
		t.Errorf("a command without a text: %q", said)
	}
}

// What the host table's one fill sets, in the core.
func sidecarHostTableSets(t *testing.T) map[string]bool {
	t.Helper()
	path := filepath.Join("..", "sidecar", "api_hosts.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	gives := map[string]bool{}
	for _, declaration := range file.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok && function.Name.Name == "ApplyServiceUrls" {
			sidecarHostGivesOf(function, "", gives)
		}
	}
	return gives
}

// What the files of directory that leg builds give a core, by syntax and by the names' declared types: "set <field>" for each
// assignment to a field of its settings, "call <method>" for what a host installs or starts on it, and "component <function>"
// for each component of the core's that is made for it.
func sidecarHostGives(t *testing.T, leg build.Context, directory string) map[string]bool {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no source in %s: %v", directory, err)
	}
	gives := map[string]bool{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		if included, err := leg.MatchFile(filepath.Split(path)); err != nil || !included {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		sidecarHostGivesOf(file, "sidecar", gives)
	}
	return gives
}

// Adds what node gives to gives. core is the name that node's file has for the core's package, "" inside it. A name counts in
// its whole file, but not in a function that gives the same name to the defaults of other settings, as the bridge's are.
func sidecarHostGivesOf(node ast.Node, core string, gives map[string]bool) {
	isType := func(expression ast.Expr, name string) bool {
		star, ok := expression.(*ast.StarExpr)
		if !ok {
			return false
		}
		if core == "" {
			identifier, ok := star.X.(*ast.Ident)
			return ok && identifier.Name == name
		}
		selector, ok := star.X.(*ast.SelectorExpr)
		return ok && fmt.Sprint(selector.X) == core && selector.Sel.Name == name
	}
	settings, cores := map[string]bool{}, map[string]bool{}
	type otherSettings struct {
		name     string
		function *ast.FuncDecl
	}
	others := []otherSettings{}
	var function *ast.FuncDecl
	ast.Inspect(node, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			function = node
		case *ast.Field:
			for _, name := range node.Names {
				settings[name.Name] = settings[name.Name] || isType(node.Type, "SidecarSettings")
				cores[name.Name] = cores[name.Name] || isType(node.Type, "Sidecar")
			}
		case *ast.AssignStmt:
			for i, value := range node.Rhs {
				if call, ok := value.(*ast.CallExpr); ok && i < len(node.Lhs) {
					name, path := fmt.Sprint(node.Lhs[i]), sidecarHostGivesPath(call.Fun)
					settings[name] = settings[name] || path == core+".DefaultSidecarSettings"
					if function != nil && path != core+".DefaultSidecarSettings" && sidecarHostGivesDefaults.MatchString(path) {
						others = append(others, otherSettings{name: name, function: function})
					}
					cores[name] = cores[name] || path == core+".NewSidecar"
				}
			}
		}
		return true
	})
	ast.Inspect(node, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for _, target := range node.Lhs {
				names := strings.Split(sidecarHostGivesPath(target), ".")
				if slices.ContainsFunc(others, func(other otherSettings) bool {
					return other.name == names[0] && other.function.Pos() <= target.Pos() && target.Pos() < other.function.End()
				}) {
					continue
				}
				for i := range names[:len(names)-1] {
					if settings[names[i]] {
						gives["set "+strings.Join(names[i+1:], ".")] = true
						break
					}
				}
			}
		case *ast.CallExpr:
			names := strings.Split(sidecarHostGivesPath(node.Fun), ".")
			for _, argument := range node.Args {
				if identifier, ok := argument.(*ast.Ident); ok && settings[identifier.Name] && names[len(names)-1] == "ApplyServiceUrls" {
					gives[sidecarHostGivesTable] = true
				}
			}
			if len(names) < 2 {
				break
			}
			on, name := names[len(names)-2], names[len(names)-1]
			switch {
			case len(names) == 2 && on == core && strings.HasPrefix(name, "New") && strings.HasSuffix(name, "Component"):
				gives["component "+name] = true
			case cores[on] && sidecarHostGivesCall.MatchString(name):
				gives["call "+name] = true
			}
		}
		return true
	})
}

// a.b.c of a chain of names, "" for anything else.
func sidecarHostGivesPath(expression ast.Expr) string {
	switch expression := expression.(type) {
	case *ast.Ident:
		return expression.Name
	case *ast.SelectorExpr:
		if path := sidecarHostGivesPath(expression.X); path != "" {
			return path + "." + expression.Sel.Name
		}
	}
	return ""
}
