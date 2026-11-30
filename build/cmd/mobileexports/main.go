// Command mobileexports rejects unexpected omissions from generated gomobile
// source. Gobind records unsupported declarations only as `// skipped` lines,
// so every Go-only surface must be an explicit policy decision here.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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

// Walks generated Java only; the directory also contains the binary source JAR.
func validateMobileExports(root string) error {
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
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()

		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(file)
		lineNumber := 0
		for scanner.Scan() {
			lineNumber++
			line := scanner.Text()
			identifier, ok := skippedIdentifier(line)
			if ok && !allowedMobileOmission(identifier) {
				unexpected = append(unexpected, fmt.Sprintf("%s:%d:%s", relativePath, lineNumber, line))
			}
		}
		return scanner.Err()
	})
	if err != nil {
		return err
	}
	if len(unexpected) == 0 {
		return nil
	}
	sort.Strings(unexpected)
	return errors.New(strings.Join(unexpected, "\n"))
}

// Reports every unexpected omission together and exits nonzero.
func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mobileexports <generated-source-directory>")
		os.Exit(2)
	}
	if err := validateMobileExports(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "Some types could not be exported:")
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
