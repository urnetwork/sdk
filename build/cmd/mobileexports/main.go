// Command mobileexports checks generated Android Java bindings for unexpected
// omissions and setters for Go-only fields marked //gomobile:noexport.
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
	"AccountPreferencesViewController.NewAccountPreferencesViewControllerWithApi": true,
	"ClientSessionViewController.NewClientSessionViewControllerWithApi":           true,
	"ClientSessionViewController.NewClientSessionViewControllerWithDevice":        true,
	"DevicesViewController.NewDevicesViewControllerWithApi":                       true,
	"FeedbackViewController.NewFeedbackViewControllerWithApi":                     true,
	"LocationsViewController.NewLocationsViewControllerWithApi":                   true,
	"NetworkUserViewController.NewNetworkUserViewControllerWithApi":               true,
	"ReferralCodeViewController.NewReferralCodeViewControllerWithApi":             true,
	"PointsLeaderboardViewController.NewPointsLeaderboardViewControllerWithApi":   true,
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
	if identifier == "Testing_NewNetworkSpaceWithUrls" || identifier == "CollapseHostNames" {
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
const mobileSDKImport = "github.com/urnetwork/sdk"

// Java class path to native setter name to the Go field it exposes.
type mobileFieldSetters map[string]map[string]string

type mobileSourceType struct {
	definition ast.Expr
	imports    []*ast.ImportSpec
}

type mobileSourcePackage struct {
	name  string
	types map[string]mobileSourceType
}

type mobileTypeReference struct {
	importPath string
	name       string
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
		{mobileSDKImport, sdkRoot},
		{mobileSDKImport + "/hotspot", filepath.Join(sdkRoot, "hotspot")},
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
	return setters, nil
}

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
				}
			}
		}
	}
	if pkg.name == "" {
		return mobileSourcePackage{}, fmt.Errorf("no Android Go sources in %s", directory)
	}
	return pkg, nil
}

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

// Gobind emits each native setter declaration on one line.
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

func validateMobileExports(root string) error {
	return validateMobileExportsWithSetters(root, nil)
}

// Walks generated Java only; the directory also contains the binary source JAR.
func validateMobileExportsWithSetters(root string, forbiddenSetters mobileFieldSetters) error {
	hasJavaSources := false
	unexpected := []string{}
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
			identifier, ok := skippedIdentifier(line)
			if ok && !allowedMobileOmission(identifier) {
				unexpected = append(unexpected, fmt.Sprintf("%s:%d:%s", relativePath, lineNumber, line))
			}
			if len(forbidden) != 0 {
				if field := forbidden[generatedSetterName(line)]; field != "" {
					unexpected = append(unexpected, fmt.Sprintf(
						"%s:%d: generated setter for //%s field %s",
						relativePath, lineNumber, mobileNoexportDirective, field,
					))
				}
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
	if len(unexpected) == 0 {
		return nil
	}
	sort.Strings(unexpected)
	return errors.New(strings.Join(unexpected, "\n"))
}

// Invoking mobileexports with one argument checks omissions using only the
// generated sources. The Android bind check also provides its SDK source root.
func runMobileExports(args []string, stderr io.Writer) int {
	const checkNoexport = "-check-noexport"
	if len(args) == 1 {
		if err := validateMobileExports(args[0]); err != nil {
			fmt.Fprintln(stderr, "Some types could not be exported:")
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if len(args) != 3 || args[0] != checkNoexport || args[1] == "" || args[2] == "" {
		fmt.Fprintln(stderr, "usage: mobileexports [-check-noexport <sdk-source-directory>] <generated-source-directory>")
		return 2
	}
	setters, err := findMobileNoexportSetters(args[1])
	if err != nil {
		fmt.Fprintln(stderr, "Read SDK field annotations:", err)
		return 1
	}
	if err := validateMobileExportsWithSetters(args[2], setters); err != nil {
		fmt.Fprintln(stderr, "Mobile export validation failed:")
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(runMobileExports(os.Args[1:], os.Stderr))
}
