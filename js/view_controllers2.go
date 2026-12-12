//go:build js

package main

import (
	"syscall/js"

	"github.com/urnetwork/sdk/v2026"
)

// More view-controller JS bindings (see view_controllers.go for conventions).
// These are the live/stateful controllers the web /app renders directly:
//   - BlockActionViewController      ad/tracker blocking + live allow/block stats
//   - LocationsViewController        grouped/promoted location browse with state
//   - DevicesViewController          the network's clients/devices, live
//   - ProviderLocationsViewController  the globe's selection + scroll wheel
// (Account-plane controllers whose screens are already correct on REST — wallet,
// network user, preferences, referral code — are intentionally not rebound;
// their VCs are request/response equivalents of the endpoints those screens use.)

func jsStringList(list *sdk.StringList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, list.Get(i))
		}
	}
	return js.ValueOf(out)
}

// ── BlockActionViewController ────────────────────────────────────────────────

func jsBlockStats(s *sdk.BlockStats) js.Value {
	if s == nil {
		return js.Null()
	}
	return js.ValueOf(map[string]any{
		"allowedCount": s.AllowedCount,
		"blockedCount": s.BlockedCount,
	})
}

// jsBlockAction is one aggregated routing decision (a cluster of ips/hosts and
// whether it was blocked). This is what the "block ads & trackers" feed shows.
// A row from BlockActionViewController carries the row's reading, the sdk's
// one rule for every app: safetyRule (the "Safety rule" chip) and
// offersRouteLocal (the row offers "Route locally"), with what decided the
// action (reason, and the override that decided it, if any).
func jsBlockAction(a *sdk.BlockAction) js.Value {
	if a == nil {
		return js.Null()
	}
	m := map[string]any{
		"time":             a.Time,
		"block":            a.Block,
		"local":            a.Local,
		"ips":              jsStringList(a.Ips),
		"hosts":            jsStringList(a.Hosts),
		"matchedIps":       jsStringList(a.MatchedIps),
		"matchedHosts":     jsStringList(a.MatchedHosts),
		"reason":           a.Reason,
		"safetyRule":       a.SafetyRule,
		"offersRouteLocal": a.OffersRouteLocal,
		"hasBlockOverride": a.BlockOverride != nil,
		"hasRouteOverride": a.RouteOverride != nil,
		"packetCount":      a.PacketCount,
		"byteCount":        a.ByteCount,
	}
	if a.BlockActionId != nil {
		m["blockActionId"] = a.BlockActionId.String()
	}
	if a.OverrideId != nil {
		m["overrideId"] = a.OverrideId.String()
	}
	return js.ValueOf(m)
}

func jsBlockActionList(list *sdk.BlockActionList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, jsBlockAction(list.Get(i)))
		}
	}
	return js.ValueOf(out)
}

func jsBlockActionViewController(
	vc *sdk.BlockActionViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}

	m := map[string]any{}

	m["close"] = jsViewControllerClose(closeController)
	m["start"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Start()
		return js.Null()
	})
	m["stop"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Stop()
		return js.Null()
	})

	m["getBlockStats"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsBlockStats(vc.GetBlockStats())
	})
	m["getBlockActions"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsBlockActionList(vc.GetBlockActions())
	})
	m["getWindowDurationSeconds"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetWindowDurationSeconds())
	})
	m["setWindowDurationSeconds"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		if 0 < len(args) {
			vc.SetWindowDurationSeconds(args[0].Int())
		}
		return js.Null()
	})
	m["getMaxBlockActions"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetMaxBlockActions())
	})
	m["setMaxBlockActions"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		if 0 < len(args) {
			vc.SetMaxBlockActions(args[0].Int())
		}
		return js.Null()
	})

	m["addBlockActionsListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddBlockActionsListener(&jsBlockActionsListener{cb}))
	})
	m["addBlockActionStatsListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddBlockActionStatsListener(&jsBlockActionStatsListener{cb}))
	})

	return js.ValueOf(m)
}

// both block listeners are signal-only (the JS side re-reads getBlockActions /
// getBlockStats on notify — same convention as the contract rows listener)
type jsBlockActionsListener struct{ cb js.Value }

func (self *jsBlockActionsListener) BlockActionsChanged() {
	self.cb.Invoke()
}

type jsBlockActionStatsListener struct{ cb js.Value }

func (self *jsBlockActionStatsListener) BlockActionStatsChanged() {
	self.cb.Invoke()
}

// ── LocationsViewController ──────────────────────────────────────────────────

func jsConnectLocationList(list *sdk.ConnectLocationList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, jsConnectLocation(list.Get(i)))
		}
	}
	return js.ValueOf(out)
}

// jsFilteredLocations groups the results the way the app's browse screen renders
// them: best matches, promoted, then countries / regions / cities / devices.
func jsFilteredLocations(f *sdk.FilteredLocations) js.Value {
	if f == nil {
		return js.Null()
	}
	return js.ValueOf(map[string]any{
		"bestMatches":  jsConnectLocationList(f.BestMatches),
		"promoted":     jsConnectLocationList(f.Promoted),
		"countries":    jsConnectLocationList(f.Countries),
		"regions":      jsConnectLocationList(f.Regions),
		"cities":       jsConnectLocationList(f.Cities),
		"devices":      jsConnectLocationList(f.Devices),
		"regionGroups": jsRegionGroupList(f.RegionGroups),
	})
}

// jsRegionGroupList: [{region: ConnectLocation | null, cities: ConnectLocation[]}]
func jsRegionGroupList(groups *sdk.RegionGroupList) js.Value {
	out := []any{}
	if groups != nil {
		for i := 0; i < groups.Len(); i += 1 {
			group := groups.Get(i)
			region := js.Null()
			if group.Region != nil {
				region = jsConnectLocation(group.Region)
			}
			out = append(out, map[string]any{
				"region": region,
				"cities": jsConnectLocationList(group.Cities),
			})
		}
	}
	return js.ValueOf(out)
}

func jsLocationsViewController(vc *sdk.LocationsViewController, closeController func()) js.Value {
	if vc == nil {
		return js.Null()
	}

	m := map[string]any{}

	m["close"] = jsViewControllerClose(closeController)
	m["start"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Start()
		return js.Null()
	})
	m["stop"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Stop()
		return js.Null()
	})

	m["getFilteredLocations"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsFilteredLocations(vc.GetFilteredLocations())
	})
	m["getFilteredLocationState"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(string(vc.GetFilteredLocationState()))
	})
	m["filterLocations"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		filter := ""
		if 0 < len(args) && args[0].Type() == js.TypeString {
			filter = args[0].String()
		}
		vc.FilterLocations(filter)
		return js.Null()
	})
	// setPostQuantumEncryption(on): for a controller with no device, the
	// post-quantum setting of the profile the page connects with
	m["setPostQuantumEncryption"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetPostQuantumEncryption(0 < len(args) && args[0].Type() == js.TypeBoolean && args[0].Bool())
		return js.Null()
	})

	m["addFilteredLocationsListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddFilteredLocationsListener(&jsFilteredLocationsListener{cb}))
	})

	return js.ValueOf(m)
}

type jsFilteredLocationsListener struct{ cb js.Value }

func (self *jsFilteredLocationsListener) FilteredLocationsChanged(
	locations *sdk.FilteredLocations,
	state sdk.FilterLocationsState,
) {
	self.cb.Invoke(jsFilteredLocations(locations), js.ValueOf(string(state)))
}

// ── DevicesViewController ────────────────────────────────────────────────────

// jsNetworkClientInfo is one client/device on the network. Connections carry
// the live connection state; the count + whether any are open is what the
// devices list needs to show online/offline.
func jsNetworkClientInfo(c *sdk.NetworkClientInfo) js.Value {
	if c == nil {
		return js.Null()
	}
	connectionCount := 0
	connected := false
	if c.Connections != nil {
		connectionCount = c.Connections.Len()
		for i := 0; i < c.Connections.Len(); i += 1 {
			if c.Connections.Get(i).DisconnectTime == nil {
				connected = true
				break
			}
		}
	}
	m := map[string]any{
		"deviceName":        c.DeviceName,
		"deviceSpec":        c.DeviceSpec,
		"deviceDescription": c.DeviceDescription,
		"provideMode":       int(c.ProvideMode),
		"connectionCount":   connectionCount,
		"connected":         connected,
	}
	if c.ClientId != nil {
		m["clientId"] = c.ClientId.String()
	}
	if c.DeviceId != nil {
		m["deviceId"] = c.DeviceId.String()
	}
	if c.CreateTime != nil {
		m["createTimeUnixMillis"] = c.CreateTime.UnixMilli()
	}
	return js.ValueOf(m)
}

func jsNetworkClientInfoList(list *sdk.NetworkClientInfoList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, jsNetworkClientInfo(list.Get(i)))
		}
	}
	return js.ValueOf(out)
}

func jsDevicesViewController(vc *sdk.DevicesViewController, closeController func()) js.Value {
	if vc == nil {
		return js.Null()
	}

	m := map[string]any{}

	m["close"] = jsViewControllerClose(closeController)
	m["start"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Start()
		return js.Null()
	})
	m["stop"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Stop()
		return js.Null()
	})

	m["addNetworkClientsListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddNetworkClientsListener(&jsNetworkClientsListener{cb}))
	})

	return js.ValueOf(m)
}

type jsNetworkClientsListener struct{ cb js.Value }

func (self *jsNetworkClientsListener) NetworkClientsChanged(list *sdk.NetworkClientInfoList) {
	self.cb.Invoke(jsNetworkClientInfoList(list))
}

// ── ProviderLocationsViewController ──────────────────────────────────────────

// The provider-locations screen's display order, selection and scroll wheel.
// `getProviderLocations` is the window in display order — west to east relative
// to the providers' centroid, then the ones with no coordinates — and is what
// the list renders, so the rows read left to right in the order
// `stepSelection` walks. Stepping clamps at the ends, so scrolling past the
// extreme west or east sticks there instead of cycling round the globe.
func jsProviderLocationsViewController(
	vc *sdk.ProviderLocationsViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}

	m := map[string]any{}

	m["close"] = jsViewControllerClose(closeController)
	m["start"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Start()
		return js.Null()
	})
	m["stop"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Stop()
		return js.Null()
	})

	// the connected providers in display order; re-read on the device's
	// connectedProviderLocationsChanged
	m["getProviderLocations"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsConnectedProviderLocations(vc.GetProviderLocations())
	})

	// "" when nothing is selected
	m["getSelectedClientId"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetSelectedClientId())
	})
	m["setSelectedClientId"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		clientId := ""
		if 0 < len(args) && args[0].Type() == js.TypeString {
			clientId = args[0].String()
		}
		vc.SetSelectedClientId(clientId)
		return js.Null()
	})
	m["stepSelection"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		if 0 < len(args) && args[0].Type() == js.TypeNumber {
			vc.StepSelection(int32(args[0].Int()))
		}
		return js.Null()
	})
	// drops the provider AND moves the selection to the nearest remaining one
	// when it was the selected provider
	m["removeProvider"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		if 0 < len(args) && args[0].Type() == js.TypeString {
			vc.RemoveProvider(args[0].String())
		}
		return js.Null()
	})

	m["addSelectedProviderLocationChangeListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddSelectedProviderLocationChangeListener(
			&jsSelectedProviderLocationChangeListener{cb},
		))
	})

	return js.ValueOf(m)
}

type jsSelectedProviderLocationChangeListener struct{ cb js.Value }

func (self *jsSelectedProviderLocationChangeListener) SelectedProviderLocationChanged() {
	self.cb.Invoke()
}
