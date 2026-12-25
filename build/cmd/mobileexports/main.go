// Command mobileexports checks the Java gobind generates for the sdk's mobile
// bindings. Gobind records unsupported declarations only as `// skipped` lines,
// so every Go-only surface must be an explicit policy decision here.
//
// Given the sdk's sources (-check-noexport, which AN-6's check_android_bind
// runs on an android/arm64 bind), it also refuses a generated setter of a field
// marked //gomobile:noexport: the pinned gobind reads neither the marker nor
// json tags, and binds such a field like any other when its type binds. The
// accessors an owner decision keeps (-noexport-exceptions, declared beside
// check_android_bind.sh) are the one exception: each is reported on every run,
// and a run that no longer generates one fails, since the decision was taken on
// the binding as it stood.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

var mobileLifecycleJoinIds = map[string]bool{
	"Api.CloseAndWait":             true,
	"AsyncLocalState.CloseAndWait": true,
	"DeviceLocal.CloseAndWait":     true,
}

// Api-only controllers exist for signed-in hosts before their device plane
// attaches. Native apps open the device-owned controllers instead, so these
// context and Api parameters are deliberately outside the gomobile surface.
// The session controller's constructors take a context as well; apps open it
// with Api.OpenClientSessionViewController or a device's
// OpenClientSessionViewController.
// Keep both gobind records explicit: it emits one on the return type and one
// on the package facade for each unsupported constructor.
var mobileApiOnlyControllerIds = map[string]bool{
	"AccountDeletionViewController.NewAccountDeletionViewControllerWithApi":       true,
	"AccountPreferencesViewController.NewAccountPreferencesViewControllerWithApi": true,
	"ClientSessionViewController.NewClientSessionViewControllerWithApi":           true,
	"ClientSessionViewController.NewClientSessionViewControllerWithDevice":        true,
	"DevicesViewController.NewDevicesViewControllerWithApi":                       true,
	"FeedbackViewController.NewFeedbackViewControllerWithApi":                     true,
	"LocationsViewController.NewLocationsViewControllerWithApi":                   true,
	"NetworkUserViewController.NewNetworkUserViewControllerWithApi":               true,
	"ReferralCodeViewController.NewReferralCodeViewControllerWithApi":             true,
	"PointsLeaderboardViewController.NewPointsLeaderboardViewControllerWithApi":   true,
	"NewAccountDeletionViewControllerWithApi":                                     true,
	"NewAccountPreferencesViewControllerWithApi":                                  true,
	"NewClientSessionViewControllerWithApi":                                       true,
	"NewClientSessionViewControllerWithDevice":                                    true,
	"NewDevicesViewControllerWithApi":                                             true,
	"NewFeedbackViewControllerWithApi":                                            true,
	"NewLocationsViewControllerWithApi":                                           true,
	"NewNetworkUserViewControllerWithApi":                                         true,
	"NewReferralCodeViewControllerWithApi":                                        true,
	"NewPointsLeaderboardViewControllerWithApi":                                   true,
}

// The extender network's go-side []string surface (EXTENDER.md F1, K6).
// gomobile binds no string slice, so an app reaches these through the
// StringList form on ExtenderSettings and the []string forms stay for go
// embedders: the two package helpers that resolve a space's values, and the
// two value fields they read. This is the CollapseHostNames case below.
var mobileExtenderStringSliceIds = map[string]bool{
	"ExtenderHosts":                             true,
	"ExtenderRootPublicKeys":                    true,
	"NetworkSpaceValues.ExtenderHosts":          true,
	"NetworkSpaceValues.ExtenderRootPublicKeys": true,
	// the bootstrap DoH lists (control_doh_urls_ipv4/_ipv6): apps read and
	// write them through NetworkSpace's StringList getters and
	// SetControlDohUrls, and the []string fields stay for go embedders
	"NetworkSpaceValues.ControlDohUrlsIpv4": true,
	"NetworkSpaceValues.ControlDohUrlsIpv6": true,
	// the mirrors of the seed bundle (extender_seed_mirrors.go), a slice of
	// entries gomobile cannot bind either: a build's mirrors come from the
	// bundled table for its host, no app screen sets them, and values that
	// name others reach the tunnel process with the exported space, so the
	// field stays for go embedders and the json of the values
	"NetworkSpaceValues.ExtenderSeedMirrors": true,
}

// The Top 200 claim's Go-only forms (sn_fleet_claim.go, sn_fleet_device.go,
// sn_fleet_disclaimer.go). Each takes a context: `provider` holds its client key
// itself (NewSnFleetDeviceWithClientKey) and runs the checks on its own context, and
// tests drive one pass at a time. Apps reach the same operations through the
// callback forms gobind binds: SnFleetClaim's Tap, Advance, Refresh,
// SubmitWalletAuthorization and Leave, and SnFleetDevice's Check, Start, Close,
// Leave and Reset, on a claim from NewSnFleetClaim and a device from
// NewSnFleetDeviceForLocal or NewSnFleetDeviceForRemote (sn_fleet_test.go). Keep
// both gobind records of the constructor: the package facade's and the return
// type's.
var mobileSnFleetGoOnlyIds = map[string]bool{
	"NewSnFleetDeviceWithClientKey":               true,
	"SnFleetDevice.NewSnFleetDeviceWithClientKey": true,
	"SnFleetClaim.AdvanceSync":                    true,
	"SnFleetClaim.LeaveSync":                      true,
	"SnFleetClaim.RefreshSync":                    true,
	"SnFleetClaim.SubmitWalletAuthorizationSync":  true,
	"SnFleetClaim.TapSync":                        true,
	"SnFleetDevice.CheckSync":                     true,
	"SnFleetDevice.LeaveSync":                     true,
	"SnFleetDevice.RunWithContext":                true,
}

// sdk.Sidecar's Go-only members (sidecar §18.5): Core hands a Go embedder the
// sidecar package's own Sidecar, which no binding carries, and CloseAndWait is
// the lifecycle join, whose context no binding carries either; apps call
// Close. Api.SetDpopSigner is sdk/sidecar.go's install of the core's ClientKey
// signer, Go only by §18.7, and its func parameter binds nowhere.
// SidecarSockets.ListenContext answers a net.Listener for a Go embedder's own
// server (SDK-M8-03), and its context binds nowhere either.
// DeviceLocal.NewBridgeLink is §17.10's BridgeHost, which the VPN component's
// own device.Bridge calls in process with connect types and a signing func
// (SDK-M8-08); no app calls it.
//
// The app interfaces of §18.7's credential rules bind whole and need no entry:
// LocalStateSealer, its LocalStateSealKey answer and its statuses,
// NewNetworkSpaceManagerWithLocalStateSealer,
// NetworkSpaceValues.SessionOnlyNetworkCredential and
// AuthNetworkClientArgs.AdminRefused (local_state_sealer_test.go).
var mobileSidecarGoOnlyIds = map[string]bool{
	"Sidecar.Core":                 true,
	"Sidecar.CloseAndWait":         true,
	"Api.SetDpopSigner":            true,
	"SidecarSockets.ListenContext": true,
	"DeviceLocal.NewBridgeLink":    true,
}

// The model routes' mirror's Go-only members (api_compute_models.go; CSRV-M11-01,
// DESIGN-COMPUTE §14.3): apps call the callback forms, ComputeModelIndex and
// ComputeModelChunk, which read under DefaultComputeModelApiSettings. The forms
// under settings take a context and are marked //gomobile:noexport, and only they
// read the settings' two durations, so those fields stay for Go hosts while the
// settings' byte bounds and DefaultComputeModelApiSettings bind.
var mobileComputeModelGoOnlyIds = map[string]bool{
	"Api.ComputeModelIndexSyncWithSettings": true,
	"Api.ComputeModelChunkSyncWithSettings": true,
	"ComputeModelApiSettings.IndexTimeout":  true,
	"ComputeModelApiSettings.ChunkTimeout":  true,
}

// The entry points an app's VPN component gives its forwarding key store through
// (sidecar §18.6's Setup, owner decision 197, QD-844; SDK-M8-06's tables): the
// setter on the settings a gomobile host builds, and the constructor that takes
// the store beside the settings, which the c abi binds too. Each must be bound:
// an omission of one is never accepted, whatever broad rule its name falls
// under. DeviceLocalSettings' rule below would otherwise hide a lost setter,
// and a component with no store sets no forwarding up. The constructor has two
// gobind records, the package facade's and the return type's.
var mobileForwardKeyStoreBoundIds = map[string]bool{
	"DeviceLocalSettings.SetForwardKeyStore":        true,
	"NewDeviceLocalWithForwardKeyStore":             true,
	"DeviceLocal.NewDeviceLocalWithForwardKeyStore": true,
}

// The exact lifecycle joins take context.Context and are for Go owners. Mobile
// callbacks retain the non-joining Close methods so they cannot self-join.
func allowedMobileOmission(identifier string) bool {
	if mobileForwardKeyStoreBoundIds[identifier] {
		return false
	}
	if mobileLifecycleJoinIds[identifier] || mobileApiOnlyControllerIds[identifier] ||
		mobileExtenderStringSliceIds[identifier] || mobileSnFleetGoOnlyIds[identifier] ||
		mobileSidecarGoOnlyIds[identifier] || mobileComputeModelGoOnlyIds[identifier] {
		return true
	}
	parts := strings.SplitN(identifier, ".", 2)
	typeName := parts[0]
	memberName := ""
	if len(parts) == 2 {
		memberName = parts[1]
	}
	// The portable socket entry point must not disappear under the broad
	// DeviceRemote RPC-internal omission policy below.
	if (typeName == "Device" || typeName == "DeviceLocal" || typeName == "DeviceRemote") && memberName == "OpenSocket" {
		return false
	}
	// OpenSocket/Socket provide the mobile surface; these standard-library
	// signatures and RPC internals are intentionally Go-only.
	if typeName == "Dialer" || typeName == "TLSDialer" || typeName == "Conn" ||
		typeName == "DeviceSocketRequest" || typeName == "DeviceSocketResponse" ||
		identifier == "SocketTLSOptions.NextProtos" || identifier == "SocketTLSOptions.TLSConfig" {
		return true
	}
	if (typeName == "Device" || typeName == "DeviceLocal") &&
		(memberName == "Dial" || memberName == "DialContext" || memberName == "DialTls" || memberName == "DialTlsContext") {
		return true
	}
	// The tunnel-only dial is the Go side of the hotspot proxy (sdk/hotspot),
	// which apps drive through its own bound api.
	if identifier == "DeviceLocal.DialTunnelOnlyContext" {
		return true
	}
	// Hosted tunnel devices use Go netip addresses and an unmap function.
	if identifier == "DeviceLocal.MapTunnelNatAddresses" {
		return true
	}

	if typeName == "DeviceLocalRpc" || typeName == "DeviceProviderIdentities" ||
		strings.HasPrefix(typeName, "DeviceRemote") ||
		strings.HasSuffix(typeName, "Rpc") || strings.Contains(typeName, "DeviceRpcDialer") ||
		strings.Contains(typeName, "DeviceRpcListener") {
		return true
	}
	if strings.Contains(identifier, "NewPlatformDeviceLocal") ||
		strings.Contains(identifier, "NewPlatformNetworkSpace") ||
		strings.Contains(identifier, "Proxy") {
		return true
	}
	if typeName == "DeviceLocal" {
		if memberName == "AddReceivePacketCallback" || memberName == "AddReceivePacketsCallback" ||
			memberName == "SendPacketsNoCopy" || memberName == "Ctx" ||
			strings.HasPrefix(memberName, "SetClientSecurityPolicyGenerator") ||
			strings.HasPrefix(memberName, "SetProviderSecurityPolicyGenerator") {
			return true
		}
	}
	if typeName == "DeviceLocalSettings" || strings.Contains(identifier, "SetUpgradeMuxSettings") {
		return true
	}
	if identifier == "Testing_NewNetworkSpaceWithUrls" || identifier == "CollapseHostNames" ||
		identifier == "HostWildcardChoices" {
		return true
	}
	if strings.Contains(identifier, "SyncWithContext") || memberName == "NewApi" ||
		memberName == "NewNetworkSpaceWithUrls" || identifier == "NewApi" ||
		identifier == "NewNetworkSpaceWithUrls" ||
		memberName == "NewNetworkSpaceWithUrlsOnExtenderHost" ||
		identifier == "NewNetworkSpaceWithUrlsOnExtenderHost" {
		return true
	}
	if strings.HasPrefix(identifier, "SnPoolClaimResult") ||
		strings.HasPrefix(identifier, "SnPoolClaimArgs") ||
		strings.HasPrefix(identifier, "SnEpochResult") || identifier == "VerifyKeysResult.Keys" {
		return true
	}
	return false
}

// Parses the stable kind and qualified identifier emitted by gobind. A line
// with the marker but an unknown shape remains a candidate so validation fails.
func skippedIdentifier(line string) (string, bool) {
	const marker = "// skipped "
	markerIndex := strings.Index(line, marker)
	if markerIndex < 0 {
		return "", false
	}
	fields := strings.Fields(line[markerIndex+len(marker):])
	if len(fields) < 2 {
		return "", true
	}
	switch fields[0] {
	case "constructor", "field", "function", "method":
		return fields[1], true
	default:
		return "", true
	}
}

const mobileNoexportDirective = "gomobile:noexport"
const mobileSdkImport = "github.com/urnetwork/sdk"

// The strict check's flags: the sdk's source directory, and the file declaring
// the generated accessors owner decisions keep.
const mobileCheckNoexportFlag = "-check-noexport"
const mobileNoexportExceptionsFlag = "-noexport-exceptions"

// Java class path to native setter name to the Go field it exposes.
type mobileFieldSetters map[string]map[string]string

// A type declaration as written, with the imports of the file declaring it.
type mobileSourceType struct {
	definition ast.Expr
	imports    []*ast.ImportSpec
	goOnly     bool
}

// The Go package name and type declarations of one bound package.
type mobileSourcePackage struct {
	name  string
	types map[string]mobileSourceType
}

// A type by its package's import path and its name.
type mobileTypeReference struct {
	importPath string
	name       string
}

// An owner decision that keeps both generated accessors of one
// //gomobile:noexport field in the binding, as QD-1757 keeps
// DeviceLocalSettings.DisableLimitedWindow's. The check reports it on every run.
// The decision was taken on the binding as it stood, so a run whose binding no
// longer generates the getter or the setter refuses for the owner to revisit
// the exception, as does a run whose sources no longer mark the field.
type mobileNoexportException struct {
	// `<go package>.<type>.<field>`, as the check names a marked field.
	field string
	// The ledger id of the owner's decision, such as QD-1757.
	decision string
	// The generated class the accessors are in, keyed as the check keys
	// classes: the Go package name's directory and `<type>.java`.
	classPath string
	getter    string
	setter    string
}

// Gomobile generates Java from the first Android ABI. Match the Go files in
// that binding view without loading or downloading dependencies.
func findMobileNoexportSetters(sdkRoot string) (mobileFieldSetters, error) {
	context := build.Default
	context.GOOS = "android"
	context.GOARCH = "arm64"
	context.CgoEnabled = true
	context.BuildTags = []string{"sdk_mobile_bind"}

	packages := make(map[string]mobileSourcePackage)
	sources := []struct {
		importPath string
		directory  string
	}{
		{mobileSdkImport, sdkRoot},
		{mobileSdkImport + "/hotspot", filepath.Join(sdkRoot, "hotspot")},
	}
	for _, source := range sources {
		pkg, err := mobilePackageTypes(context, source.directory)
		if err != nil {
			return nil, err
		}
		packages[source.importPath] = pkg
	}
	setters := make(mobileFieldSetters)
	for _, source := range sources {
		addMobileNoexportSetters(setters, source.importPath, packages)
	}
	if err := addHarnessRouteRestrictions(setters, packages[mobileSdkImport]); err != nil {
		return nil, err
	}
	return setters, nil
}

// Parses the non-test Go files of one directory that the binding's build
// context selects, without type checking them.
func mobilePackageTypes(context build.Context, directory string) (mobileSourcePackage, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return mobileSourcePackage{}, err
	}
	pkg := mobileSourcePackage{types: map[string]mobileSourceType{}}
	fileSet := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		matches, err := context.MatchFile(directory, name)
		if err != nil {
			return mobileSourcePackage{}, err
		}
		if !matches {
			continue
		}
		path := filepath.Join(directory, name)
		file, err := parser.ParseFile(fileSet, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return mobileSourcePackage{}, err
		}
		if pkg.name != "" && pkg.name != file.Name.Name {
			return mobileSourcePackage{}, fmt.Errorf("found packages %s and %s in %s", pkg.name, file.Name.Name, directory)
		}
		pkg.name = file.Name.Name
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.TYPE {
				continue
			}
			for _, spec := range general.Specs {
				typeSpec := spec.(*ast.TypeSpec)
				if typeSpec.Name.Name == "_" {
					continue
				}
				if _, exists := pkg.types[typeSpec.Name.Name]; exists {
					return mobileSourcePackage{}, fmt.Errorf("duplicate type %s in %s", typeSpec.Name.Name, directory)
				}
				pkg.types[typeSpec.Name.Name] = mobileSourceType{
					definition: typeSpec.Type,
					imports:    file.Imports,
					goOnly: !typeSpec.Assign.IsValid() && typeSpec.TypeParams == nil &&
						(hasMobileNoexportDirective(typeSpec.Doc) || len(general.Specs) == 1 && hasMobileNoexportDirective(general.Doc)),
				}
			}
		}
	}
	if pkg.name == "" {
		return mobileSourcePackage{}, fmt.Errorf("no Android Go sources in %s", directory)
	}
	return pkg, nil
}

// Adds the setter gobind would generate for each marked, exported field of
// each exported struct type the package declares.
func addMobileNoexportSetters(setters mobileFieldSetters, importPath string, packages map[string]mobileSourcePackage) {
	pkg := packages[importPath]
	for typeName := range pkg.types {
		if !ast.IsExported(typeName) {
			continue
		}
		reference := mobileTypeReference{importPath: importPath, name: typeName}
		structType := mobileUnderlyingStruct(reference, packages, map[mobileTypeReference]bool{})
		if structType == nil {
			continue
		}
		classPath := filepath.Join(pkg.name, typeName+".java")
		for _, field := range structType.Fields.List {
			if !hasMobileNoexportDirective(field.Doc) && !hasMobileNoexportDirective(field.Comment) {
				continue
			}
			names := field.Names
			if len(names) == 0 {
				names = []*ast.Ident{embeddedFieldName(field.Type)}
			}
			for _, name := range names {
				if name == nil || !name.IsExported() {
					continue
				}
				if setters[classPath] == nil {
					setters[classPath] = map[string]string{}
				}
				setters[classPath]["set"+name.Name] = pkg.name + "." + typeName + "." + name.Name
			}
		}
	}
}

// Gobind uses the underlying struct even when an exported type is defined
// from another named type. Follow its declaration within the bound packages.
func mobileUnderlyingStruct(reference mobileTypeReference, packages map[string]mobileSourcePackage, visited map[mobileTypeReference]bool) *ast.StructType {
	pkg := packages[reference.importPath]
	declared, ok := pkg.types[reference.name]
	if !ok || visited[reference] {
		return nil
	}
	visited[reference] = true
	expression := declared.definition
	for {
		switch expressionType := expression.(type) {
		case *ast.StructType:
			return expressionType
		case *ast.Ident:
			importPath := reference.importPath
			if _, local := pkg.types[expressionType.Name]; !local {
				importPath = boundMobileImport(".", declared.imports, packages)
			}
			next := mobileTypeReference{importPath: importPath, name: expressionType.Name}
			return mobileUnderlyingStruct(next, packages, visited)
		case *ast.SelectorExpr:
			qualifier, ok := expressionType.X.(*ast.Ident)
			if !ok {
				return nil
			}
			importPath := boundMobileImport(qualifier.Name, declared.imports, packages)
			next := mobileTypeReference{importPath: importPath, name: expressionType.Sel.Name}
			return mobileUnderlyingStruct(next, packages, visited)
		case *ast.ParenExpr:
			expression = expressionType.X
		case *ast.IndexExpr:
			expression = expressionType.X
		case *ast.IndexListExpr:
			expression = expressionType.X
		default:
			return nil
		}
	}
}

// Import names are scoped to the file containing the type declaration.
func boundMobileImport(qualifier string, imports []*ast.ImportSpec, packages map[string]mobileSourcePackage) string {
	for _, spec := range imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		pkg, bound := packages[importPath]
		if err != nil || !bound {
			continue
		}
		name := pkg.name
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == qualifier {
			return importPath
		}
	}
	return ""
}

// Whether a comment line starts with the marker, as a directive or as a word.
func hasMobileNoexportDirective(comments *ast.CommentGroup) bool {
	if comments == nil {
		return false
	}
	// CommentGroup.Text removes directives, so inspect the original comments.
	for _, comment := range comments.List {
		if line, ok := strings.CutPrefix(comment.Text, "//"); ok {
			if words := strings.Fields(line); len(words) > 0 && words[0] == mobileNoexportDirective {
				return true
			}
		}
	}
	return false
}

// The name an embedded field takes: its type's, without pointer or type
// arguments.
func embeddedFieldName(expression ast.Expr) *ast.Ident {
	switch expression := expression.(type) {
	case *ast.Ident:
		return expression
	case *ast.SelectorExpr:
		return expression.Sel
	case *ast.StarExpr:
		return embeddedFieldName(expression.X)
	case *ast.IndexExpr:
		return embeddedFieldName(expression.X)
	case *ast.IndexListExpr:
		return embeddedFieldName(expression.X)
	}
	return nil
}

// Gobind emits each native setter declaration on one line. A method whose name
// is a marked field's setter name matches too, which refuses rather than
// passes the ambiguity.
func generatedSetterName(line string) string {
	signature, ok := strings.CutPrefix(strings.TrimSpace(line), "public ")
	if !ok {
		return ""
	}
	signature = strings.TrimPrefix(signature, "final ")
	signature, ok = strings.CutPrefix(signature, "native void ")
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(signature, "(")
	if !ok {
		return ""
	}
	return strings.TrimSpace(name)
}

// Gobind emits each native getter declaration on one line too: its Java type,
// which holds no space, then the name and no parameters.
func generatedGetterName(line string) string {
	signature, ok := strings.CutPrefix(strings.TrimSpace(line), "public ")
	if !ok {
		return ""
	}
	signature = strings.TrimPrefix(signature, "final ")
	signature, ok = strings.CutPrefix(signature, "native ")
	if !ok {
		return ""
	}
	_, signature, ok = strings.Cut(signature, " ")
	if !ok {
		return ""
	}
	name, parameters, ok := strings.Cut(signature, "(")
	if !ok || !strings.HasPrefix(strings.TrimSpace(parameters), ")") {
		return ""
	}
	return strings.TrimSpace(name)
}

// Reads the exceptions declared beside check_android_bind.sh: one per line,
// `<go package>.<type>.<field> <decision>`, after blank lines and `#` comments.
// A line of any other shape, or a field declared twice, refuses the run.
func readMobileNoexportExceptions(path string) ([]mobileNoexportException, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	exceptions := []mobileNoexportException{}
	declaredFields := map[string]bool{}
	scanner := bufio.NewScanner(file)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		exception, err := parseMobileNoexportException(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, lineNumber, err)
		}
		if declaredFields[exception.field] {
			return nil, fmt.Errorf("%s:%d: %s is declared twice", path, lineNumber, exception.field)
		}
		declaredFields[exception.field] = true
		exceptions = append(exceptions, exception)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return exceptions, nil
}

// One declaration: the field's Go package name, exported type and exported
// field, then the ledger id of the decision, capital letters, a dash and digits.
func parseMobileNoexportException(line string) (mobileNoexportException, error) {
	words := strings.Fields(line)
	if len(words) != 2 {
		return mobileNoexportException{}, fmt.Errorf("want `<go package>.<type>.<field> <decision>`, got %q", line)
	}
	field, decision := words[0], words[1]
	parts := strings.Split(field, ".")
	if len(parts) != 3 || !token.IsIdentifier(parts[0]) || !token.IsIdentifier(parts[1]) ||
		!token.IsIdentifier(parts[2]) || !token.IsExported(parts[1]) || !token.IsExported(parts[2]) {
		return mobileNoexportException{}, fmt.Errorf("%q is not <go package>.<exported type>.<exported field>", field)
	}
	prefix, number, found := strings.Cut(decision, "-")
	if !found || prefix == "" || number == "" ||
		strings.Trim(prefix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" || strings.Trim(number, "0123456789") != "" {
		return mobileNoexportException{}, fmt.Errorf("%q is not a decision's ledger id, such as QD-1757", decision)
	}
	return mobileNoexportException{
		field:     field,
		decision:  decision,
		classPath: filepath.Join(parts[0], parts[1]+".java"),
		getter:    "get" + parts[2],
		setter:    "set" + parts[2],
	}, nil
}

// Checks omissions alone, as the release build does.
func validateMobileExports(root string) error {
	return validateMobileExportsWithSetters(root, nil, nil, io.Discard)
}

// Walks generated Java only; the directory also contains the binary source JAR.
// With forbiddenSetters (the setters of the sdk's marked fields), a generated
// setter of a marked field fails the check unless one of exceptions keeps it.
// An exception passes only when its field is still marked and the binding
// generates its getter and its setter once each; it is reported to report
// then, and otherwise fails the check for the owner's revisit.
func validateMobileExportsWithSetters(root string, forbiddenSetters mobileFieldSetters, exceptions []mobileNoexportException, report io.Writer) error {
	hasJavaSources := false
	unexpected := []string{}
	// an exception the sources no longer back keeps nothing
	staleExceptions := make([]bool, len(exceptions))
	for i, exception := range exceptions {
		if forbiddenSetters[exception.classPath][exception.setter] != exception.field {
			staleExceptions[i] = true
			unexpected = append(unexpected, fmt.Sprintf(
				"%s keeps the generated accessors of %s, which the sources no longer declare as a //%s field of a bound type: the exception needs the owner's revisit",
				exception.decision, exception.field, mobileNoexportDirective,
			))
		}
	}
	// where the binding generated each exception's getter and setter
	exceptionGetterLocations := make([][]string, len(exceptions))
	exceptionSetterLocations := make([][]string, len(exceptions))
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".java" {
			return nil
		}
		hasJavaSources = true
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()

		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// Gobind appends the Go package name to the Java package prefix.
		classPath := filepath.Join(filepath.Base(filepath.Dir(relativePath)), filepath.Base(relativePath))
		forbidden := forbiddenSetters[classPath]
		scanner := bufio.NewScanner(file)
		lineNumber := 0
		for scanner.Scan() {
			lineNumber++
			line := scanner.Text()
			location := fmt.Sprintf("%s:%d", relativePath, lineNumber)
			identifier, ok := skippedIdentifier(line)
			// Keep generic RPC and proxy exceptions outside the route class.
			if ok && (classPath == mobileHarnessRouteClass || !allowedMobileOmission(identifier)) &&
				!mobileHarnessRouteOmission(classPath, line, forbiddenSetters) {
				unexpected = append(unexpected, location+":"+line)
			}
			getter := generatedGetterName(line)
			setter := generatedSetterName(line)
			if mobileHarnessRouteAccessor(classPath, getter, setter) {
				unexpected = append(unexpected, location+": generated accessor of a Go-only Harness route identifier")
			}
			if getter != "" {
				for i, exception := range exceptions {
					if exception.classPath == classPath && exception.getter == getter {
						exceptionGetterLocations[i] = append(exceptionGetterLocations[i], location)
					}
				}
			}
			field := forbidden[setter]
			if setter == "" || field == "" {
				continue
			}
			kept := false
			for i, exception := range exceptions {
				if !staleExceptions[i] && exception.classPath == classPath && exception.setter == setter && exception.field == field {
					exceptionSetterLocations[i] = append(exceptionSetterLocations[i], location)
					kept = true
				}
			}
			if !kept {
				unexpected = append(unexpected, fmt.Sprintf(
					"%s: generated setter for //%s field %s",
					location, mobileNoexportDirective, field,
				))
			}
		}
		return scanner.Err()
	})
	if err != nil {
		return err
	}
	if forbiddenSetters != nil && !hasJavaSources {
		return fmt.Errorf("no generated Java sources in %s", root)
	}
	for i, exception := range exceptions {
		if staleExceptions[i] {
			continue
		}
		getterLocations := exceptionGetterLocations[i]
		setterLocations := exceptionSetterLocations[i]
		problems := []string{}
		checkCount := func(kind string, name string, locations []string) {
			switch len(locations) {
			case 0:
				problems = append(problems, fmt.Sprintf("no longer generates its %s %s", kind, name))
			case 1:
			default:
				problems = append(problems, fmt.Sprintf(
					"generates its %s %s %d times (%s)", kind, name, len(locations), strings.Join(locations, ", "),
				))
			}
		}
		checkCount("getter", exception.getter, getterLocations)
		checkCount("setter", exception.setter, setterLocations)
		if len(problems) != 0 {
			unexpected = append(unexpected, fmt.Sprintf(
				"%s keeps both generated accessors of %s, and the binding %s: the exception needs the owner's revisit",
				exception.decision, exception.field, strings.Join(problems, " and "),
			))
			continue
		}
		fmt.Fprintf(
			report,
			"exception %s: %s is marked //%s, and the binding keeps its generated getter %s (%s) and setter %s (%s), as %s decided; every other generated setter of a marked field fails this check\n",
			exception.decision, exception.field, mobileNoexportDirective,
			exception.getter, getterLocations[0], exception.setter, setterLocations[0], exception.decision,
		)
	}
	if len(unexpected) == 0 {
		return nil
	}
	sort.Strings(unexpected)
	return errors.New(strings.Join(unexpected, "\n"))
}

// One argument checks omissions in the generated sources alone, as the release
// build does. -check-noexport adds the sdk's source directory, so a generated
// setter of a marked field fails too, and -noexport-exceptions the file
// declaring the accessors owner decisions keep, each reported to stdout. Exits
// 0 when the check passes, 1 when it finds anything, and 2 on a usage error.
func runMobileExports(args []string, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 1 {
		if err := validateMobileExports(args[0]); err != nil {
			fmt.Fprintln(stderr, "Some types could not be exported:")
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	exceptionsPath := ""
	switch {
	case len(args) == 3 && args[0] == mobileCheckNoexportFlag && args[1] != "" && args[2] != "":
	case len(args) == 5 && args[0] == mobileCheckNoexportFlag && args[1] != "" &&
		args[2] == mobileNoexportExceptionsFlag && args[3] != "" && args[4] != "":
		exceptionsPath = args[3]
	default:
		fmt.Fprintf(
			stderr,
			"usage: mobileexports [%s <sdk-source-directory> [%s <file>]] <generated-source-directory>\n",
			mobileCheckNoexportFlag, mobileNoexportExceptionsFlag,
		)
		return 2
	}
	sdkRoot := args[1]
	generatedRoot := args[len(args)-1]
	exceptions := []mobileNoexportException{}
	if exceptionsPath != "" {
		var err error
		exceptions, err = readMobileNoexportExceptions(exceptionsPath)
		if err != nil {
			fmt.Fprintln(stderr, "Read the kept accessors' exceptions:", err)
			return 1
		}
	}
	setters, err := findMobileNoexportSetters(sdkRoot)
	if err != nil {
		fmt.Fprintln(stderr, "Read SDK field annotations:", err)
		return 1
	}
	if err := validateMobileExportsWithSetters(generatedRoot, setters, exceptions, stdout); err != nil {
		fmt.Fprintln(stderr, "Mobile export validation failed:")
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(runMobileExports(os.Args[1:], os.Stdout, os.Stderr))
}
