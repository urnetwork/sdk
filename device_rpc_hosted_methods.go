//go:build !sidecar_page

package sdk

import (
	"reflect"
	"slices"
)

// device_rpc_hosted_methods.go -- what the device rpc serves on a hosted device
// (deviceRpcSettings.DisableHostedIncompatible, set by DeviceLocal.StartHostedRpc).
//
// A hosted device is controlled over the rpc alone, by a page or an app that
// isn't on its host, so it serves only what is listed here. A method in none of
// the lists answers "rpc: can't find method", as an older device answers, and a
// new method is refused until it's listed: TestHostedDeviceRpcMethodsAreSorted
// fails for one that is neither served nor refused by name. The same goes for the
// state a remote sends with a sync, and the state the device answers it with.
//
// A refused read answers an error too, and not an empty value: only a remote of an
// earlier release sends one, and only when its app calls it, never by itself. That
// remote then reconnects.

// The session of a remote, the api requests and connections it sends through the
// device, and messaging, which answers on its own that a hosted device has none.
var hostedDeviceRpcSessionMethodNames = []string{
	"HttpGetRaw",
	"HttpPostRaw",
	"HttpPostRawChunked",
	"Socket",
	"Subprotocol",
	"Sync",
	"SyncReverse",
}

// What a page or an app controls the device with.
var hostedDeviceRpcControlMethodNames = []string{
	"AddBlockActionOverride",
	"Optimize",
	"Reconnect",
	"RemoveBlockActionOverride",
	"RemoveConnectedProvider",
	"RemoveDestination",
	"RetryClientLimit",
	"RetryClientLimitAfterChange",
	"RotateUniqueIp",
	"SetAllowForeground",
	"SetAutomaticOptimize",
	"SetBlockActionOverrides",
	"SetBlockerEnabled",
	"SetCanPromptIntroFunnel",
	"SetCanRefer",
	"SetCanShowRatingDialog",
	"SetConnectLocation",
	"SetDefaultLocation",
	"SetDestination",
	"SetOffline",
	"SetPerformanceProfile",
	"Shuffle",
	"StopTestingConnectedProviders",
	"TestConnectedProviders",
	"TestConnectedProvidersRun",
}

// Reads.
var hostedDeviceRpcReadMethodNames = []string{
	"EgressSecurityPolicyReasons",
	"EgressSecurityPolicyStats",
	"GetAllowForeground",
	"GetAlwaysUseExtenders",
	"GetAutomaticOptimize",
	"GetBlockActionOverrides",
	"GetBlockActions",
	"GetBlockStats",
	"GetBlockerEnabled",
	"GetBridgeStatus",
	"GetCanPromptIntroFunnel",
	"GetCanRefer",
	"GetCanShowRatingDialog",
	"GetClientLimitStatus",
	"GetConnectEnabled",
	"GetConnectLocation",
	"GetContractStatus",
	"GetDefaultLocation",
	"GetDestinationExits",
	"GetDnsBlockedCount",
	"GetDnsLookups",
	"GetDnsResolverSettings",
	"GetDnsResolverStatus",
	"GetEgressContractDetails",
	"GetEgressContractStats",
	"GetExitFilterStatus",
	"GetExits",
	"GetExtenderProvideStatus",
	"GetExtenderStats",
	"GetExtenderStatus",
	"GetHotspotProxyDevices",
	"GetHotspotProxyStatus",
	"GetIngressContractDetails",
	"GetIngressContractStats",
	"GetLocalOverrideAppIds",
	"GetMeasurementsEnabled",
	"GetNetworkPeers",
	"GetOffline",
	"GetOptimizeStatus",
	"GetPacketStats",
	"GetPerformanceProfile",
	"GetPostQuantumUnavailable",
	"GetProvideControlMode",
	"GetProvideEnabled",
	"GetProvideExtender",
	"GetProvideExtenderPortMapping",
	"GetProvideMode",
	"GetProvideNetworkMode",
	"GetProvidePaused",
	"GetProvideShareLimits",
	"GetProvideShareStatus",
	"GetProviderConnected",
	"GetProviderEgressContractDetails",
	"GetProviderEgressContractStats",
	"GetProviderFamilyTransportStatus",
	"GetProviderIdentities",
	"GetProviderIngressContractDetails",
	"GetProviderIngressContractStats",
	"GetProviderPacketStats",
	"GetProviderTransportSettings",
	"GetPublicIdentityKey",
	"GetReliabilityMetrics",
	"GetReliabilitySettings",
	"GetRouteLocal",
	"GetShouldShowRatingDialog",
	"GetSupportsExtenderPin",
	"GetTransportDelay",
	"GetTransportSettings",
	"GetTunnelStarted",
	"GetUniqueIpRotationState",
	"GetVpnInterfaceWhileOffline",
	"GetWindowStatus",
	"IngressSecurityPolicyReasons",
	"IngressSecurityPolicyStats",
	"WindowMonitorEvents",
}

// Listeners, which hear what the reads answer.
var hostedDeviceRpcListenerMethodNames = []string{
	"AddAllowForegroundChangeListener",
	"AddBlockActionOverridesChangeListener",
	"AddBlockActionWindowChangeListener",
	"AddBlockStatsChangeListener",
	"AddBlockerEnabledChangeListener",
	"AddBridgeStatusChangeListener",
	"AddCanPromptIntroFunnelChangeListener",
	"AddCanReferChangeListener",
	"AddCanShowRatingDialogChangeListener",
	"AddClientLimitStatusChangeListener",
	"AddConnectChangeListener",
	"AddConnectLocationChangeListener",
	"AddContractStatusChangeListener",
	"AddDefaultLocationChangeListener",
	"AddDnsLookupWindowChangeListener",
	"AddDnsResolverSettingsChangeListener",
	"AddDnsResolverStatusChangeListener",
	"AddEgressContractDetailsChangeListener",
	"AddEgressContractStatsChangeListener",
	"AddExitFilterStatusChangeListener",
	"AddExtenderProvideStatusChangeListener",
	"AddExtenderStatusChangeListener",
	"AddHotspotProxyDeviceEventListener",
	"AddHotspotProxyDevicesChangeListener",
	"AddHotspotProxyStatusChangeListener",
	"AddIngressContractDetailsChangeListener",
	"AddIngressContractStatsChangeListener",
	"AddNetworkPeersChangeListener",
	"AddOfflineChangeListener",
	"AddOptimizeStatusChangeListener",
	"AddPacketStatsChangeListener",
	"AddPerformanceProfileChangeListener",
	"AddPostQuantumUnavailableChangeListener",
	"AddProvideChangeListener",
	"AddProvideControlModeChangeListener",
	"AddProvideModeChangeListener",
	"AddProvideNetworkModeChangeListener",
	"AddProvidePausedChangeListener",
	"AddProvideShareStatusChangeListener",
	"AddProviderEgressContractDetailsChangeListener",
	"AddProviderEgressContractStatsChangeListener",
	"AddProviderIdentityChangeListener",
	"AddProviderIngressContractDetailsChangeListener",
	"AddProviderIngressContractStatsChangeListener",
	"AddProviderPacketStatsChangeListener",
	"AddProviderTransportSettingsChangeListener",
	"AddRouteLocalChangeListener",
	"AddTransportDelayChangeListener",
	"AddTransportSettingsChangeListener",
	"AddTunnelChangeListener",
	"AddUniqueIpRotationStateChangeListener",
	"AddVpnInterfaceWhileOfflineChangeListener",
	"AddWindowMonitorEventListener",
	"AddWindowStatusChangeListener",
	"RemoveAllowForegroundChangeListener",
	"RemoveBlockActionOverridesChangeListener",
	"RemoveBlockActionWindowChangeListener",
	"RemoveBlockStatsChangeListener",
	"RemoveBlockerEnabledChangeListener",
	"RemoveBridgeStatusChangeListener",
	"RemoveCanPromptIntroFunnelChangeListener",
	"RemoveCanReferChangeListener",
	"RemoveCanShowRatingDialogChangeListener",
	"RemoveClientLimitStatusChangeListener",
	"RemoveConnectChangeListener",
	"RemoveConnectLocationChangeListener",
	"RemoveContractStatusChangeListener",
	"RemoveDefaultLocationChangeListener",
	"RemoveDnsLookupWindowChangeListener",
	"RemoveDnsResolverSettingsChangeListener",
	"RemoveDnsResolverStatusChangeListener",
	"RemoveEgressContractDetailsChangeListener",
	"RemoveEgressContractStatsChangeListener",
	"RemoveExitFilterStatusChangeListener",
	"RemoveExtenderProvideStatusChangeListener",
	"RemoveExtenderStatusChangeListener",
	"RemoveHotspotProxyDeviceEventListener",
	"RemoveHotspotProxyDevicesChangeListener",
	"RemoveHotspotProxyStatusChangeListener",
	"RemoveIngressContractDetailsChangeListener",
	"RemoveIngressContractStatsChangeListener",
	"RemoveNetworkPeersChangeListener",
	"RemoveOfflineChangeListener",
	"RemoveOptimizeStatusChangeListener",
	"RemovePacketStatsChangeListener",
	"RemovePerformanceProfileChangeListener",
	"RemovePostQuantumUnavailableChangeListener",
	"RemoveProvideChangeListener",
	"RemoveProvideControlModeChangeListener",
	"RemoveProvideModeChangeListener",
	"RemoveProvideNetworkModeChangeListener",
	"RemoveProvidePausedChangeListener",
	"RemoveProvideShareStatusChangeListener",
	"RemoveProviderEgressContractDetailsChangeListener",
	"RemoveProviderEgressContractStatsChangeListener",
	"RemoveProviderIdentityChangeListener",
	"RemoveProviderIngressContractDetailsChangeListener",
	"RemoveProviderIngressContractStatsChangeListener",
	"RemoveProviderPacketStatsChangeListener",
	"RemoveProviderTransportSettingsChangeListener",
	"RemoveRouteLocalChangeListener",
	"RemoveTransportDelayChangeListener",
	"RemoveTransportSettingsChangeListener",
	"RemoveTunnelChangeListener",
	"RemoveUniqueIpRotationStateChangeListener",
	"RemoveVpnInterfaceWhileOfflineChangeListener",
	"RemoveWindowMonitorEventListener",
	"RemoveWindowStatusChangeListener",
}

// Setters and commands that have no effect on a hosted device: they belong to a
// device on its owner's own hardware. Each answers success without running,
// since a remote closes its session on an error, and a released one may still
// send them. A listener here is never told.
var hostedDeviceRpcNoEffectMethodNames = []string{
	"AddProvideSecretKeysListener",
	"AllowHotspotProxyDevice",
	"ApplyExtenderReset",
	"DisconnectHotspotProxyDevice",
	"FlushGlog",
	"InitProvideSecretKeys",
	"LoadProvideSecretKeys",
	"RegenerateHotspotProxyCredentials",
	"RemoveProvideSecretKeysListener",
	"SetAlwaysUseExtenders",
	"SetControlIpFamilyPolicy",
	"SetDnsResolverSettings",
	"SetHotspotProxyDeviceLabel",
	"SetHotspotProxyEnabled",
	"SetHotspotProxyNotifyOnJoin",
	"SetIngressDns",
	"SetLogVerbosity",
	"SetMeasurementsEnabled",
	"SetProvideControlMode",
	"SetProvideExtender",
	"SetProvideExtenderPortMapping",
	"SetProvideMode",
	"SetProvideNetworkMode",
	"SetProvidePaused",
	"SetProvideShareLimits",
	"SetProviderTransportSettings",
	"SetRouteLocal",
	"SetTransportSettings",
	"SetTunnelStarted",
	"SetVpnInterfaceWhileOffline",
	"SimulateNetworkChange",
}

var hostedDeviceLocalRpcMethodTable deviceRpcMethodTable

// The forward service of a hosted device: the listed methods of
// deviceLocalRpcMethods.
func hostedDeviceLocalRpcMethods() map[string]*deviceRpcMethod {
	return hostedDeviceLocalRpcMethodTable.get(newHostedDeviceLocalRpcMethods)
}

func newHostedDeviceLocalRpcMethods() map[string]*deviceRpcMethod {
	methods := deviceLocalRpcMethods()
	hostedMethods := map[string]*deviceRpcMethod{}
	for _, methodNames := range [][]string{
		hostedDeviceRpcSessionMethodNames,
		hostedDeviceRpcControlMethodNames,
		hostedDeviceRpcReadMethodNames,
		hostedDeviceRpcListenerMethodNames,
	} {
		for _, methodName := range methodNames {
			if method, ok := methods[methodName]; ok {
				hostedMethods[methodName] = method
			}
		}
	}
	for _, methodName := range hostedDeviceRpcNoEffectMethodNames {
		if method, ok := methods[methodName]; ok {
			noEffectMethod := *method
			noEffectMethod.noEffect = true
			hostedMethods[methodName] = &noEffectMethod
		}
	}
	return hostedMethods
}

// The state of a sync that a hosted device applies, by its field in
// DeviceRemoteState. The rest of the state is dropped.
var hostedDeviceRemoteStateFieldNames = []string{
	"AllowForeground",
	"AutomaticOptimize",
	"BlockActionOverrides",
	"BlockerEnabled",
	"CanPromptIntroFunnel",
	"CanRefer",
	"CanShowRatingDialog",
	"DefaultLocation",
	"Destination",
	"Location",
	"Offline",
	"PerformanceProfile",
	"RemoveDestination",
	"ResetEgressSecurityPolicyStats",
	"ResetIngressSecurityPolicyStats",
	"Shuffle",
}

// The state a hosted device answers a sync with, by its field in
// DeviceRemoteState. A remote keeps what it knew of a field that is left out.
var hostedDeviceToldStateFieldNames = []string{
	"AllowForeground",
	"AlwaysUseExtenders",
	"AutomaticOptimize",
	"BlockActionOverrides",
	"BlockerEnabled",
	"CanPromptIntroFunnel",
	"CanRefer",
	"CanShowRatingDialog",
	"ConnectEnabled",
	"ContractStatus",
	"DefaultLocation",
	"DnsResolverSettings",
	"EgressSecurityPolicyStats",
	"IngressSecurityPolicyStats",
	"Location",
	"MeasurementsEnabled",
	"Offline",
	"PerformanceProfile",
	"ProvideControlMode",
	"ProvideEnabled",
	"ProvideExtender",
	"ProvideExtenderPortMapping",
	"ProvideMode",
	"ProvideNetworkMode",
	"ProvidePaused",
	"ProvideShareLimits",
	"ProviderTransportSettings",
	"ProviderTransportStatus",
	"ReliabilitySettings",
	"RouteLocal",
	"TransportSettings",
	"TransportStatus",
	"TunnelStarted",
	"VpnInterfaceWhileOffline",
	"WindowStatus",
}

// state with every field unset that isn't in fieldNames.
func deviceRemoteStateOfFields(state DeviceRemoteState, fieldNames []string) DeviceRemoteState {
	stateValue := reflect.ValueOf(&state).Elem()
	for i := range stateValue.NumField() {
		if !slices.Contains(fieldNames, stateValue.Type().Field(i).Name) {
			stateValue.Field(i).SetZero()
		}
	}
	return state
}
