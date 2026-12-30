//go:build !ios_extension && !js

// The network's listeners for the apps (DESIGN-COMPUTE §15.3's Listeners(), §26; R-LSTN-1, R-LSTN-4, R-LSTN-9,
// D-LSTN-14; LSTN-M13-14): the view controller the apps' Account › Bridge and desktop menu bind, gomobile-safe, its
// structures JSON text, over the local core's listeners component in process, or on the remote backend over ur
// daemon's listeners methods (the root's listeners_daemon.go). Both answer the JSON the root's listeners_app.go builds,
// so every surface shows the same (D-LSTN-14).
//
//	List(optionsJson)       §26.8's answer, {"include_own_view": bool} its options; remote: listeners.view, whose
//	                        device rows also carry lan_devices, [{name, address}], the LAN devices each host shares that
//	                        this desktop may reach, from ur daemon's discovery while it views (QD-1863); the local
//	                        backend, a phone's, holds no DNS-SD view, so its rows carry none and a shared device's /32
//	                        shows in subnets alone (DESIGN §17.7.1's Later)
//	Refresh(sidecarId)      a live ask of one device; "" asks as the Listeners section's opening does, this device's
//	                        tables at once and the person's other devices, and raises listeners:publish's request at
//	                        the section's first open (§26.6); remote: listeners.refresh, then listeners.prompt
//	Label(port, proto, text, serviceType)
//	                        the person's word for a port and its Bonjour type ("none", or "" for the port's own), text ""
//	                        clearing it: the person's act in the app's UI alone; remote: the Confirm method
//	                        listeners.label, sent confirmed
//	Hide(port, proto, on)   a hide at once; on false an unhide, the person's act, since it opens the entry to the
//	                        listeners rule again (§26.6); remote: listeners.hide, or the Confirm method listeners.unhide
//	HideDevice(on)          the device hidden at once, or shown again by the person's act; remote: listeners.hide_device,
//	                        an unhide sent confirmed
//	Map(sidecarId, port, proto)
//	                        "map it" for an enclave container's socket (§26.4's Enclaves; LSTN-M14-01): `ur bridge expose`
//	                        run on the enclave over the person's own root session, its expose then waiting for their
//	                        approval, the person's act in the app's UI alone; it returns once that expose ended; the
//	                        local backend refuses it where its bridge installed no SSH client; remote: the Confirm method
//	                        listeners.map, sent confirmed on a session of its own while it waits
//	AddListener(listener)   OnListenersChanged at each change of a list, this device's own included, and OnUiRequest with
//	                        listeners:publish's request at the first start after the feature ships, the first listener a
//	                        run adds (§26.6); local: an open view of the viewer, its lease and its live answers, and the
//	                        VPN component's status; remote: listeners.watch long-polled on a session of its own while the
//	                        listener stays, the daemon holding a view open as the local backend does and answering at a
//	                        change or its wait's end, a change told once, and listeners.prompt
//	Confirm()               this desktop's first list, the person's act in the app's UI alone (§26.6); remote: the
//	                        Confirm method listeners.confirm, sent confirmed
//	PlanRule(entryJson)     BR4's blocked endpoint (AN-21 without roles; the root's listeners_rule_plan.go): the one rule
//	                        that would open an entry of List's answer, {"sidecar", "kind", "proto", "port"}, and who else
//	                        it would open it to, counted on the device over the whole signed policy, with a plan id and
//	                        whether this device may add it; reading only; remote: listeners.plan_rule
//	AddRule(planId)         adds the planned rule, the person's act in the app's UI alone: added, may_not_edit on a device
//	                        that writes no policy (whose person asks instead), or stale where the plan lapsed or the
//	                        policy moved; remote: the Confirm method listeners.add_rule, sent confirmed
//	PlanAccess(entryJson, forMillis)
//	                        BR4 for a person who may not add the rule (Q-UI-30; the root's listeners_access.go): who
//	                        decides about access to the entry, for how long it can be asked for, and where their request
//	                        stands; reading only; remote: listeners.plan_access
//	AskAccess(askJson)      asks for it, {"sidecar", "kind", "proto", "port", "for_ms", "reason", "key"}, key naming the
//	                        deciders the person was shown, the person's act in the app's UI alone; remote: the Confirm
//	                        method listeners.ask_access, sent confirmed
//	CancelAccess(entryJson) takes back the request that waits, their act too; remote: the Confirm method
//	                        listeners.cancel_access, sent confirmed
//
// On a Community island (D-LSTN-14; DESIGN-COMPUTE §26.8's Community island row) List's lists is "own": this device's
// store holds only its own island's files, so a device paired with this one, and a device of another island, shows only
// while the viewer holds its live answer, never stored, its address, private name and badges the asker_view the host
// gave, its address only where it checks as the host's derivation (the root's listeners_view.go). Refresh(sidecarId)
// asks such a device by its sidecar id, a paired one over the pairing and another island's over the listeners-only
// session any two islands of a network hold (DESIGN §8's D-ACL-28); remote: listeners.refresh, whose device takes the
// sidecar id, or the private name an answer gave. The section's opening asks each paired device too, and the desktop
// menu, reading lists own, asks each online device it lists at its opening within its bounds
// (network_menu_view_controller.go's sidecarsToAskWithLock). The bound app may list top-level devices with its
// own network credential. The core resolves only their own signed bindings and asks over verified sessions.
// Incomplete: /network/clients omits EnrollWithDevice's child clients. A parent's connection is no evidence
// about a child. Discovery of those peers needs a server source of online bound children in this network.
// A remote daemon has no app network credential and gets no such source here.
//
// The app host, on the local backend: SetForwardingDevice hands this wrapper the app's device (bindDevice), and once the
// core holds its identity its listeners component is bound to it (sidecar.BindListenersApp): the VPN component's maps,
// forwards and addresses from its status, kept from the device's listener so a build never waits on the device RPC;
// its listed set as the hook's sink (DeviceLocal in process, the device RPC to an Apple extension), handed again to a
// bridge the device role rebuilt or a VPN component that restarted, which a status shows by an older set's generation;
// device's BridgeListenerReach as the viewer's; whether the app's VPN carries the network; and the OS's tables where a
// desktop app's platform lets it read them, none on a phone, which then lists its forwards, maps and services alone
// (§26.4).
//
// The screens it serves (DESIGN-UI.md): BR1 by device and BR2 a device (List's devices and entries with their badges,
// their subnets and, on a desktop, their lan_devices, Copy by an entry's address, Open by its open_url, Label, Hide,
// Hide device and Unhide), BR3 by endpoint (each entry's kind and badge, and the LAN devices kind from lan_devices),
// BR4 a blocked endpoint (its blocked badge and the fix List names, then PlanRule's rule and who else it opens the
// entry to, and AddRule), and D3, the desktop menu (List with include_own_view false, AddListener's changes,
// Refresh). Label, an unhide and Confirm are the app's UI's alone, never a tool's or a run's: no MCP tool or Harness
// reaches them. Nothing here runs in the VPN extension. Safe for concurrent use.

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// The daemon's listeners methods (the root's listeners_daemon.go), named here since a mobile build links none of the
// daemon's code; TestListenersControlWireMatchesTheDaemon holds them to that source on the legs that build it.
const (
	sidecarControlMethodListenersView       = "listeners.view"
	sidecarControlMethodListenersPrompt     = "listeners.prompt"
	sidecarControlMethodListenersRefresh    = "listeners.refresh"
	sidecarControlMethodListenersLabel      = "listeners.label"
	sidecarControlMethodListenersHide       = "listeners.hide"
	sidecarControlMethodListenersUnhide     = "listeners.unhide"
	sidecarControlMethodListenersHideDevice = "listeners.hide_device"
	sidecarControlMethodListenersConfirm    = "listeners.confirm"
	sidecarControlMethodListenersMap        = "listeners.map"
	sidecarControlMethodListenersWatch      = "listeners.watch"
	sidecarControlMethodListenersPlanRule   = "listeners.plan_rule"
	sidecarControlMethodListenersAddRule    = "listeners.add_rule"

	sidecarControlMethodListenersPlanAccess   = "listeners.plan_access"
	sidecarControlMethodListenersAskAccess    = "listeners.ask_access"
	sidecarControlMethodListenersCancelAccess = "listeners.cancel_access"
)

var (
	// What Listeners answers with neither a local core nor a remote backend: a closed Sidecar.
	errSidecarListenersNoCore = errors.New("listeners: this Sidecar has no core, local or remote")
	// A request the method cannot take; the text names no value it held.
	errSidecarListenersRequest = errors.New("listeners: the request is malformed")
)

// A listener of the network's listeners.
type SidecarListenersListener interface {
	// A list changed, this device's own among them: List answers anew.
	OnListenersChanged()
	// listeners:publish's request (§26.6, §7.6): a ui_request's JSON of kind disclosure, its id and version alone. Only
	// the person's acknowledgment answers it (Sidecar.AckDisclosure), after the app showed the whole text.
	OnUiRequest(requestJson string)
}

// The listeners' tunables in the sdk.
type sidecarListenersSettings struct {
	// The bound of one listeners.watch call on the remote backend: the daemon's wait (ListenersSettings.DaemonWatchWait,
	// 25 s) and a margin: 35 s, as agents.watch's.
	WatchCallTimeout time.Duration
	// The first wait before listeners.watch is called again after a failure: 1 s, doubling at each failure in a row up
	// to WatchRetryMaxInterval, and back to this once a call answers.
	WatchRetryMinInterval time.Duration
	// The longest such wait: 30 s.
	WatchRetryMaxInterval time.Duration
}

// The defaults, the only place one is set.
func defaultSidecarListenersSettings() *sidecarListenersSettings {
	return &sidecarListenersSettings{
		WatchCallTimeout:      35 * time.Second,
		WatchRetryMinInterval: 1 * time.Second,
		WatchRetryMaxInterval: 30 * time.Second,
	}
}

// The params the daemon's methods take, as listeners_daemon.go names them.
type sidecarControlListenersViewParams struct {
	Network        string `json:"network,omitempty"`
	IncludeOwnView bool   `json:"include_own_view,omitempty"`
}

type sidecarControlListenersPromptParams struct {
	Network string `json:"network,omitempty"`
	Moment  string `json:"moment"`
}

type sidecarControlListenersPromptReply struct {
	UiRequest json.RawMessage `json:"ui_request,omitempty"`
}

type sidecarControlListenersRefreshParams struct {
	Network string `json:"network,omitempty"`
	Device  string `json:"device,omitempty"`
}

type sidecarControlListenersPortParams struct {
	Network string `json:"network,omitempty"`
	Port    string `json:"port"`
}

type sidecarControlListenersLabelParams struct {
	Network string `json:"network,omitempty"`
	Port    string `json:"port"`
	Text    string `json:"text,omitempty"`
	Type    string `json:"type,omitempty"`
	Clear   bool   `json:"clear,omitempty"`
}

type sidecarControlListenersHideDeviceParams struct {
	Network string `json:"network,omitempty"`
	Hidden  bool   `json:"hidden"`
}

type sidecarControlListenersConfirmParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarControlListenersMapParams struct {
	Network string `json:"network,omitempty"`
	Device  string `json:"device"`
	Port    string `json:"port"`
}

type sidecarControlListenersWatchParams struct {
	Network        string `json:"network,omitempty"`
	IncludeOwnView bool   `json:"include_own_view,omitempty"`
	Cursor         string `json:"cursor,omitempty"`
}

type sidecarControlListenersPlanRuleParams struct {
	Network string `json:"network,omitempty"`
	Sidecar string `json:"sidecar"`
	Kind    string `json:"kind"`
	Proto   string `json:"proto,omitempty"`
	Port    int64  `json:"port"`
}

type sidecarControlListenersAddRuleParams struct {
	Network string `json:"network,omitempty"`
	PlanId  string `json:"plan_id"`
}

type sidecarControlListenersPlanAccessParams struct {
	Network string `json:"network,omitempty"`
	sidecar.ListenersRuleEntry
	ForMs int64 `json:"for_ms,omitempty"`
}

type sidecarControlListenersAskAccessParams struct {
	Network string `json:"network,omitempty"`
	sidecar.ListenersAccessAsk
}

type sidecarControlListenersCancelAccessParams struct {
	Network string `json:"network,omitempty"`
	sidecar.ListenersRuleEntry
}

type sidecarControlListenersWatchReply struct {
	Cursor  string `json:"cursor"`
	Changed bool   `json:"changed"`
}

// Only the app can show private entries and receive disclosure requests.
// The menu watches the published list without spending the app's prompt.
type sidecarListenersWatch struct {
	SidecarListenersListener
	app bool
}

// The network's listeners for the apps, each ip:port (description). Made once per Sidecar, at Listeners()'s first call;
// safe for concurrent use.
type SidecarListeners struct {
	// the Sidecar's ctx and backends, which its methods call
	args     *sidecarComputeArgs
	settings *sidecarListenersSettings
	// a test's component in place of the local core's; nil reads the core's
	component func() (*sidecar.ListenersComponent, error)

	stateLock sync.Mutex
	// the listeners added and not closed, by their sequence
	listeners   map[uint64]sidecarListenersWatch
	listenerSeq uint64
	// the first-start request was asked for this run
	startPrompted bool
	// the app host's device and its binding, on the local backend
	device  sidecarListenersDevice
	binding *sidecarListenersAppBinding
	closed  bool
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarListeners(args *sidecarComputeArgs) *SidecarListeners {
	return &SidecarListeners{
		args:      args,
		settings:  defaultSidecarListenersSettings(),
		listeners: map[uint64]sidecarListenersWatch{},
	}
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarListeners) ctx() context.Context {
	if self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// The local core's listeners component, or the remote backend to call; one of them.
func (self *SidecarListeners) backend() (*sidecar.ListenersComponent, sidecarBackend, error) {
	switch {
	case self.component != nil:
		component, err := self.component()
		return component, nil, err
	case self.args.local != nil:
		component, err := self.args.local.Listeners()
		return component, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarListenersNoCore
}

// optionsJson into options, strictly; "" leaves it as it is.
func sidecarListenersDecode(optionsJson string, options any) error {
	if err := sidecarComputeDecode(optionsJson, options); err != nil {
		return errSidecarListenersRequest
	}
	return nil
}

// Reads an act's JSON, whose entry names a device and a port.
func sidecarListenersDecodeEntry(actJson string, act any, entry *sidecar.ListenersRuleEntry) error {
	if actJson == "" {
		return errSidecarListenersRequest
	}
	if err := sidecarListenersDecode(actJson, act); err != nil {
		return err
	}
	if _, err := sidecar.ParseId(entry.Sidecar); err != nil {
		return errSidecarListenersRequest
	}
	if _, _, err := sidecar.ListenersAppPort(entry.Port, entry.Proto); err != nil {
		return errSidecarListenersRequest
	}
	return nil
}

// The one rule that would open a blocked entry and who else it opens it to (the file's PlanRule row), entryJson an entry
// of List's answer with its device's sidecar id; reading only.
func (self *SidecarListeners) PlanRule(entryJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		entry := &sidecar.ListenersRuleEntry{}
		if err := sidecarListenersDecodeEntry(entryJson, entry, entry); err != nil {
			return "", err
		}
		component, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlListenersPlanRuleParams{Network: sidecarSupportNetwork(remote), Sidecar: entry.Sidecar,
				Kind: entry.Kind, Proto: entry.Proto, Port: entry.Port}
			if err := remote.call(self.ctx(), sidecarControlMethodListenersPlanRule, params, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		plan, err := component.PlanRule(self.ctx(), entry)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(plan)
		if err != nil {
			return "", err
		}
		return string(data), nil
	})
}

// Adds the rule planId names (the file's AddRule row): the person's act in the app's UI alone.
func (self *SidecarListeners) AddRule(planId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if planId == "" {
			return "", errSidecarListenersRequest
		}
		component, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlListenersAddRuleParams{Network: sidecarSupportNetwork(remote), PlanId: planId}
			// the person confirmed it in the app's UI (D-CORE-13); the daemon refuses it otherwise
			if err := remote.call(self.ctx(), sidecarControlMethodListenersAddRule, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		result, err := component.AddRule(self.ctx(), sidecar.SidecarActConfirmed, false, planId)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(result)
		if err != nil {
			return "", err
		}
		return string(data), nil
	})
}

// Who decides about access to a blocked entry, for how long, and where the person's request stands (the file's PlanAccess
// row); reading only.
func (self *SidecarListeners) PlanAccess(entryJson string, forMillis int64) (string, error) {
	entry := &sidecar.ListenersRuleEntry{}
	return self.access(func() error {
		return sidecarListenersDecodeEntry(entryJson, entry, entry)
	}, func(component *sidecar.ListenersComponent) (*sidecar.ListenersAccess, error) {
		return component.PlanAccess(self.ctx(), entry, forMillis)
	}, func(network string) (string, any, bool) {
		return sidecarControlMethodListenersPlanAccess, &sidecarControlListenersPlanAccessParams{Network: network, ListenersRuleEntry: *entry, ForMs: forMillis}, false
	})
}

// Asks for access to a blocked entry (the file's AskAccess row): the person's act in the app's UI alone.
func (self *SidecarListeners) AskAccess(askJson string) (string, error) {
	ask := &sidecar.ListenersAccessAsk{}
	return self.access(func() error {
		return sidecarListenersDecodeEntry(askJson, ask, &ask.ListenersRuleEntry)
	}, func(component *sidecar.ListenersComponent) (*sidecar.ListenersAccess, error) {
		return component.AskAccess(self.ctx(), sidecar.SidecarActConfirmed, false, ask)
	}, func(network string) (string, any, bool) {
		return sidecarControlMethodListenersAskAccess, &sidecarControlListenersAskAccessParams{Network: network, ListenersAccessAsk: *ask}, true
	})
}

// Takes back the request for an entry (the file's CancelAccess row): the person's act in the app's UI alone.
func (self *SidecarListeners) CancelAccess(entryJson string) (string, error) {
	entry := &sidecar.ListenersRuleEntry{}
	return self.access(func() error {
		return sidecarListenersDecodeEntry(entryJson, entry, entry)
	}, func(component *sidecar.ListenersComponent) (*sidecar.ListenersAccess, error) {
		return component.CancelAccess(self.ctx(), sidecar.SidecarActConfirmed, false, entry)
	}, func(network string) (string, any, bool) {
		return sidecarControlMethodListenersCancelAccess, &sidecarControlListenersCancelAccessParams{Network: network, ListenersRuleEntry: *entry}, true
	})
}

// One of the three calls about access: on the local core's component, or the daemon's method, sent confirmed for an act.
func (self *SidecarListeners) access(decode func() error, local func(component *sidecar.ListenersComponent) (*sidecar.ListenersAccess, error),
	params func(network string) (method string, params any, confirmed bool)) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := decode(); err != nil {
			return "", err
		}
		component, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			method, each, confirmed := params(sidecarSupportNetwork(remote))
			if err := remote.call(self.ctx(), method, each, confirmed, &result); err != nil {
				return "", sidecarRemoteKnown(err, sidecar.ErrListenersAccessUnavailable, sidecar.ErrListenersAccessNoRule, sidecar.ErrListenersAccessStale,
					sidecar.ErrListenersAccessNotWaiting, sidecar.ErrListenersAccessTooMany)
			}
			return string(result), nil
		}
		access, err := local(component)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(access)
		if err != nil {
			return "", err
		}
		return string(data), nil
	})
}

// Every device's entries with their badges and their lists' ages, as §26.8's answer (the file's List row).
func (self *SidecarListeners) List(optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		options := &sidecar.ListenersAppListOptions{}
		if err := sidecarListenersDecode(optionsJson, options); err != nil {
			return "", err
		}
		component, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlListenersViewParams{Network: sidecarSupportNetwork(remote), IncludeOwnView: options.IncludeOwnView}
			if err := remote.call(self.ctx(), sidecarControlMethodListenersView, params, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		answer, err := component.AppList(self.ctx(), options)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(answer)
		if err != nil {
			return "", err
		}
		return string(data), nil
	})
}

// A live ask of sidecarId, or with "" as the Listeners section's opening asks (the file's Refresh row).
func (self *SidecarListeners) Refresh(sidecarId string) error {
	return traceWithError(func() error {
		component, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlListenersRefreshParams{Network: sidecarSupportNetwork(remote), Device: sidecarId}
			if err := remote.call(self.ctx(), sidecarControlMethodListenersRefresh, params, false, nil); err != nil {
				return err
			}
		} else if err := component.AppRefresh(self.ctx(), sidecarId); err != nil {
			return err
		}
		if sidecarId == "" {
			// the section's opening: listeners:publish's request at its first open
			self.prompt(sidecar.ListenersPromptOpen, self.listenersNow(true))
		}
		return nil
	})
}

// The person's label for port, or with text "" its clearing (the file's Label row): their act in the app's UI alone.
func (self *SidecarListeners) Label(port int64, proto string, text string, serviceType string) error {
	return traceWithError(func() error {
		listenersProtocol, listenersPort, err := sidecar.ListenersAppPort(port, proto)
		if err != nil {
			return errSidecarListenersRequest
		}
		component, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlListenersLabelParams{
				Network: sidecarSupportNetwork(remote),
				Port:    sidecar.ListenersPortText(listenersProtocol, listenersPort),
				Text:    text,
				Type:    serviceType,
				Clear:   text == "",
			}
			// the person confirmed it in the app's UI (D-CORE-13); the daemon refuses it otherwise
			return remote.call(self.ctx(), sidecarControlMethodListenersLabel, params, true, nil)
		}
		var label *sidecar.ListenersLabel
		if text != "" {
			label = &sidecar.ListenersLabel{Text: text, Type: serviceType}
		}
		return component.Label(sidecar.SidecarActConfirmed, false, listenersProtocol, listenersPort, label)
	})
}

// Hides port at once, or with on false unhides it, the person's act (the file's Hide row).
func (self *SidecarListeners) Hide(port int64, proto string, on bool) error {
	return traceWithError(func() error {
		listenersProtocol, listenersPort, err := sidecar.ListenersAppPort(port, proto)
		if err != nil {
			return errSidecarListenersRequest
		}
		component, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlListenersPortParams{
				Network: sidecarSupportNetwork(remote),
				Port:    sidecar.ListenersPortText(listenersProtocol, listenersPort),
			}
			if on {
				return remote.call(self.ctx(), sidecarControlMethodListenersHide, params, false, nil)
			}
			return remote.call(self.ctx(), sidecarControlMethodListenersUnhide, params, true, nil)
		}
		if on {
			return component.Hide(listenersProtocol, listenersPort)
		}
		return component.Unhide(sidecar.SidecarActConfirmed, false, listenersProtocol, listenersPort)
	})
}

// Hides this device whole at once, or with on false shows it again, the person's act (the file's HideDevice row).
func (self *SidecarListeners) HideDevice(on bool) error {
	return traceWithError(func() error {
		component, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlListenersHideDeviceParams{Network: sidecarSupportNetwork(remote), Hidden: on}
			return remote.call(self.ctx(), sidecarControlMethodListenersHideDevice, params, !on, nil)
		}
		return component.HideDevice(sidecar.SidecarActConfirmed, false, on)
	})
}

// "map it" for the container socket at port of the enclave sidecarId names (the file's Map row): the person's act in
// the app's UI alone.
func (self *SidecarListeners) Map(sidecarId string, port int64, proto string) error {
	return traceWithError(func() error {
		listenersProtocol, listenersPort, err := sidecar.ListenersAppPort(port, proto)
		if err != nil {
			return errSidecarListenersRequest
		}
		enclaveId, err := sidecar.ParseId(sidecarId)
		if err != nil {
			return errSidecarListenersRequest
		}
		component, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlListenersMapParams{
				Network: sidecarSupportNetwork(remote),
				Device:  enclaveId.String(),
				Port:    sidecar.ListenersPortText(listenersProtocol, listenersPort),
			}
			// the daemon holds the call to its MapTimeout while the enclave's expose waits for the person, whose approval
			// this app sends over the shared session meanwhile
			return sidecarCallApart(self.ctx(), remote, sidecarControlMethodListenersMap, params, true, nil)
		}
		// the component's own root session, SSH's client, which refuses where this app's bridge installed none
		_, err = component.Map(self.ctx(), sidecar.SidecarActConfirmed, false, enclaveId, listenersProtocol, listenersPort, nil)
		return err
	})
}

// The person's confirmation of this desktop's own first list, their act in the app's UI alone (the file's Confirm row).
func (self *SidecarListeners) Confirm() error {
	return traceWithError(func() error {
		component, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlListenersConfirmParams{Network: sidecarSupportNetwork(remote)}
			return remote.call(self.ctx(), sidecarControlMethodListenersConfirm, params, true, nil)
		}
		return component.Confirm(sidecar.SidecarActConfirmed, false)
	})
}

// Adds listener (the file's AddListener row); the Sub removes it.
func (self *SidecarListeners) AddListener(listener SidecarListenersListener) (Sub, error) {
	return self.addListener(sidecarListenersWatch{SidecarListenersListener: listener, app: true})
}

// Subscribe before the first read. The same view must select the initial
// cursor and every subsequent poll, including after reconnecting.
func (self *SidecarListeners) addListener(watch sidecarListenersWatch) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		listener := watch.SidecarListenersListener
		if listener == nil {
			return nil, errSidecarListenersRequest
		}
		component, remote, err := self.backend()
		if err != nil {
			return nil, err
		}
		var stop func()
		if remote == nil {
			viewer, err := component.Viewer()
			if err != nil {
				return nil, err
			}
			closeView, err := viewer.Open(listener.OnListenersChanged)
			if err != nil {
				return nil, err
			}
			stop = closeView
		} else {
			// the daemon is asked first, so one that holds no listeners answers its error here rather than a listener
			// that never hears; its first answer is the cursor alone
			first := &sidecarControlListenersWatchReply{}
			params := &sidecarControlListenersWatchParams{Network: sidecarSupportNetwork(remote), IncludeOwnView: watch.app}
			if err := remote.call(self.ctx(), sidecarControlMethodListenersWatch, params, false, first); err != nil {
				return nil, err
			}
			ctx, cancel := context.WithCancel(self.ctx())
			go connect.HandleError(func() { self.watchRemote(ctx, remote, first.Cursor, watch) })
			stop = cancel
		}
		listenerId, first := func() (uint64, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.listenerSeq += 1
			self.listeners[self.listenerSeq] = watch
			first := watch.app && !self.startPrompted
			if first {
				self.startPrompted = true
			}
			return self.listenerSeq, first
		}()
		if first {
			// the first start after the feature ships: the first listener this run adds
			self.prompt(sidecar.ListenersPromptStart, []SidecarListenersListener{listener})
		}
		return newSub(func() {
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.listeners, listenerId)
			}()
			stop()
		}), nil
	})
}

// Return active listeners, excluding the tray for disclosure requests.
func (self *SidecarListeners) listenersNow(appOnly bool) []SidecarListenersListener {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	listeners := make([]SidecarListenersListener, 0, len(self.listeners))
	for _, watch := range self.listeners {
		if !appOnly || watch.app {
			listeners = append(listeners, watch.SidecarListenersListener)
		}
	}
	return listeners
}

// Tells every listener a list changed, on a goroutine of its own.
func (self *SidecarListeners) tellChanged() {
	listeners := self.listenersNow(false)
	if len(listeners) == 0 {
		return
	}
	go connect.HandleError(func() {
		for _, listener := range listeners {
			listener.OnListenersChanged()
		}
	})
}

// Raises listeners:publish's request at moment to listeners where one is due, on a goroutine of its own: the core's on
// the local backend, the daemon's listeners.prompt on the remote one.
func (self *SidecarListeners) prompt(moment sidecar.ListenersPromptMoment, listeners []SidecarListenersListener) {
	if len(listeners) == 0 {
		return
	}
	go connect.HandleError(func() {
		requestJson, err := self.promptJson(moment)
		if err != nil || len(requestJson) == 0 || bytes.Equal(requestJson, []byte("null")) {
			return
		}
		for _, listener := range listeners {
			listener.OnUiRequest(string(requestJson))
		}
	})
}

// listeners:publish's request at moment as JSON, empty where none is due.
func (self *SidecarListeners) promptJson(moment sidecar.ListenersPromptMoment) ([]byte, error) {
	component, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	if remote != nil {
		reply := &sidecarControlListenersPromptReply{}
		params := &sidecarControlListenersPromptParams{Network: sidecarSupportNetwork(remote), Moment: string(moment)}
		if err := remote.call(self.ctx(), sidecarControlMethodListenersPrompt, params, false, reply); err != nil {
			return nil, err
		}
		return reply.UiRequest, nil
	}
	request, err := component.DisclosurePrompt(self.ctx(), moment)
	if err != nil || request == nil {
		return nil, err
	}
	return json.Marshal(request)
}

// Long-polls listeners.watch from cursor on a session of its own until ctx ends, telling listener once at each answer
// that moved (the file's AddListener row), and calling again after a failure once its wait passes, as agents.watch's
// listener does. The daemon answers at once only at a change, so the loop calls no faster than the lists change.
func (self *SidecarListeners) watchRemote(ctx context.Context, remote sidecarBackend, cursor string, watch sidecarListenersWatch) {
	var channel sidecarControlChannel
	defer func() {
		if channel != nil {
			channel.close()
		}
	}()
	dialer, ownSession := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	failureCount := 0
	for ctx.Err() == nil {
		if 0 < failureCount {
			wait := self.settings.WatchRetryMinInterval
			for i := 1; i < failureCount && wait < self.settings.WatchRetryMaxInterval; i += 1 {
				wait *= 2
			}
			reconnect := connect.NewPacedReconnect(min(wait, self.settings.WatchRetryMaxInterval))
			select {
			case <-ctx.Done():
				return
			case <-reconnect.After():
			}
		}
		callCtx, cancel := context.WithTimeout(ctx, self.settings.WatchCallTimeout)
		reply := &sidecarControlListenersWatchReply{}
		params := &sidecarControlListenersWatchParams{Network: sidecarSupportNetwork(remote), IncludeOwnView: watch.app, Cursor: cursor}
		var err error
		if !ownSession {
			err = remote.call(callCtx, sidecarControlMethodListenersWatch, params, false, reply)
		} else {
			if channel == nil {
				channel, err = dialer.dialOwn(callCtx)
				if err != nil {
					channel = nil
				}
			}
			if channel != nil {
				err = channel.call(callCtx, sidecarControlMethodListenersWatch, params, false, reply)
				var refusal *sidecarControlError
				if err != nil && !errors.As(err, &refusal) {
					// the session is gone; the next call dials another
					channel.close()
					channel = nil
				}
			}
		}
		cancel()
		if err != nil {
			failureCount += 1
			if sidecarStartOfRefusal(err) != sidecarStartNone {
				// it starts still, and answers once it has
				failureCount = 1
			}
			continue
		}
		failureCount = 0
		if reply.Cursor != "" {
			cursor = reply.Cursor
		}
		if reply.Changed && ctx.Err() == nil {
			watch.OnListenersChanged()
		}
	}
}

// What the app host reads of the app's device (the file's app host paragraph): its VPN component's status and its
// changes, whether its VPN runs, and the listed set's channel. DeviceLocal and DeviceRemote.
type sidecarListenersDevice interface {
	GetBridgeStatus() *BridgeStatus
	AddBridgeStatusChangeListener(listener BridgeStatusChangeListener) Sub
	GetTunnelStarted() bool
	AddTunnelChangeListener(listener TunnelChangeListener) Sub
	deviceListenersChannel
}

var (
	_ sidecarListenersDevice = (*DeviceLocal)(nil)
	_ sidecarListenersDevice = (*DeviceRemote)(nil)
)

// One binding of the app host: its run, which ends at stop.
type sidecarListenersAppBinding struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Ends the binding's run and waits for it.
func (self *sidecarListenersAppBinding) stop() {
	self.cancel()
	<-self.done
}

// Binds the local core's listeners to the app's device (the file's app host paragraph), in place of the device bound
// before; nothing on the remote backend, whose daemon binds its own, or for a device that is not an app's.
func (self *SidecarListeners) bindDevice(device Device) {
	local := self.args.local
	listenersDevice, ok := device.(sidecarListenersDevice)
	if local == nil || !ok || listenersDevice == nil {
		return
	}
	ctx, cancel := context.WithCancel(self.ctx())
	binding := &sidecarListenersAppBinding{cancel: cancel, done: make(chan struct{})}
	previous, bound := func() (*sidecarListenersAppBinding, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.device == listenersDevice {
			return nil, false
		}
		previous := self.binding
		self.device, self.binding = listenersDevice, binding
		return previous, true
	}()
	if !bound {
		cancel()
		return
	}
	go connect.HandleError(func() {
		defer close(binding.done)
		if previous != nil {
			// one host at a time: the earlier device's binding ends before this one binds
			previous.stop()
		}
		self.runAppHost(ctx, local, listenersDevice, device.GetApi())
	})
}

// The app host's run: once the core holds its identity, the core's listeners bound over device until ctx ends.
func (self *SidecarListeners) runAppHost(ctx context.Context, local *sidecar.Sidecar, device sidecarListenersDevice, api *Api) {
	if _, err := awaitSidecarIdentity(ctx, local); err != nil {
		return
	}
	unbindHarness := bindAppHarnessRoster(ctx, local, device)
	defer unbindHarness()
	unbindPrivateNames := bindAppPrivateNames(ctx, local)
	defer unbindPrivateNames()
	component, err := local.Listeners()
	if err != nil {
		return
	}
	host := newSidecarListenersAppHost(device, func() {
		component.Changed()
		self.tellChanged()
	}, component.ResendListed, self.args.support)
	defer host.close()
	// a desktop app's tables where its platform lets the app read them; none on a phone, which lists as one (§26.4)
	discoverer, err := sidecar.NewListenersDiscoverer(nil)
	if err != nil {
		discoverer = nil
	}
	unbind, err := local.BindListenersApp(&sidecar.ListenersAppHostArgs{
		Discoverer: discoverer,
		Status:     host.listenersStatus,
		Sink:       host,
		Reach:      sidecarListenersReach,
		Overlay:    host.overlay,
	})
	if err != nil {
		if discoverer != nil {
			discoverer.Close()
		}
		return
	}
	defer unbind()
	if viewer, err := component.Viewer(); api != nil && err == nil {
		viewer.SetIslandPeers(func(askCtx context.Context) ([]sidecar.Id, error) {
			identity := local.Identity()
			if identity == nil || ctx.Err() != nil {
				return nil, sidecar.ErrListenersIslandPeers
			}
			askCtx, cancel := context.WithCancel(askCtx)
			defer cancel()
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
			clients, err := sidecarListenersOnlineClients(askCtx, api, identity.NetworkId)
			if err != nil {
				return nil, err
			}
			return local.ListenersIslandPeers(askCtx, identity.NetworkId, clients)
		})
		defer viewer.SetIslandPeers(nil)
	}
	self.tellChanged()
	<-ctx.Done()
}

// Only the app's own network credential can list clients. Drop a reply that crossed a sign-in change.
// Server may leave network_id zero on its device list. The core always verifies the signed binding's network.
func sidecarListenersOnlineClients(ctx context.Context, api *Api, networkId sidecar.Id) ([]sidecar.Id, error) {
	credential := api.networkCredential()
	if id, ok := credentialNetworkId(credential); !ok || sidecar.Id(id) != networkId {
		return nil, ErrNetworkCredentialRequired
	}
	clients := []sidecar.Id{}
	cursor := ""
	readCursors := map[string]bool{}
	for {
		data, err := api.teamConnectedClients(ctx, cursor)
		if err != nil || api.networkCredential() != credential {
			return nil, sidecar.ErrListenersIslandPeers
		}
		var list struct {
			Clients []struct {
				ClientId       sidecar.Id  `json:"client_id"`
				NetworkId      sidecar.Id  `json:"network_id"`
				SourceClientId *sidecar.Id `json:"source_client_id"`
				Connections    []struct {
					ClientId       sidecar.Id `json:"client_id"`
					DisconnectTime *time.Time `json:"disconnect_time"`
				} `json:"connections"`
			} `json:"clients"`
			NextCursor string `json:"next_cursor"`
		}
		if json.Unmarshal(data, &list) != nil || list.Clients == nil {
			return nil, sidecar.ErrListenersIslandPeers
		}
		for _, client := range list.Clients {
			if client.ClientId == (sidecar.Id{}) || client.SourceClientId != nil || slices.Contains(clients, client.ClientId) ||
				(client.NetworkId != (sidecar.Id{}) && client.NetworkId != networkId) {
				continue
			}
			for _, connection := range client.Connections {
				if connection.ClientId == client.ClientId && connection.DisconnectTime == nil {
					clients = append(clients, client.ClientId)
					break
				}
			}
		}
		if list.NextCursor == "" {
			return clients, nil
		}
		if cursor = list.NextCursor; readCursors[cursor] {
			return nil, sidecar.ErrListenersIslandPeers
		}
		readCursors[cursor] = true
	}
}

// Ends the app host and refuses a later device: the Sidecar's Close.
func (self *SidecarListeners) close() {
	binding := func() *sidecarListenersAppBinding {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		binding := self.binding
		self.binding = nil
		return binding
	}()
	if binding != nil {
		binding.stop()
	}
}

// The app host over one device (the file's app host paragraph): the VPN component's status and VPN state as last told,
// the listed set's sink, and changed at each change of either. A hook that lost its set, a bridge the device role rebuilt
// or a VPN component that restarted, both of which hold none, shows in a status as a generation below the newest set
// handed to it, and resend asks the core to hand it the set again, once a set. Safe for concurrent use.
type sidecarListenersAppHost struct {
	support      *sidecarSupportLog
	supportState sidecarSupportForwarding
	device       sidecarListenersDevice
	changed      func()
	// asks the core for the set in force again (ListenersComponent.ResendListed)
	resend func()

	report atomic.Pointer[sidecarListenersAppReport]
	// A nil value distinguishes an unread tunnel from a reported stop.
	tunnel atomic.Pointer[bool]
	// the newest set's generation handed to the hook, kept before the call so a hook rebuilt while it runs reads below
	// it in its next status; and the generation a resend was last asked for, so a lost set asks once
	listedGeneration atomic.Uint64
	resendAsked      atomic.Uint64

	stateLock sync.Mutex
	statusSub Sub
	tunnelSub Sub
}

// A host over device, its status and VPN state read once, then kept from the device's listeners.
func newSidecarListenersAppHost(device sidecarListenersDevice, changed func(), resend func(), support *sidecarSupportLog) *sidecarListenersAppHost {
	host := &sidecarListenersAppHost{device: device, changed: changed, resend: resend, support: support}
	// A refresh may reach the listener before the first read returns.
	statusSub := device.AddBridgeStatusChangeListener(host)
	host.report.CompareAndSwap(nil, sidecarListenersAppReportOf(device.GetBridgeStatus()))
	tunnelSub := device.AddTunnelChangeListener(host)
	tunnelStarted := device.GetTunnelStarted()
	host.tunnel.CompareAndSwap(nil, &tunnelStarted)
	host.observeForwarding()
	func() {
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		host.statusSub, host.tunnelSub = statusSub, tunnelSub
	}()
	return host
}

// Keep the posture, forwarding counters and status from the same report together.
type sidecarListenersAppReport struct {
	status   *sidecar.ListenersAppStatus
	state    string
	hosting  bool
	compiled int64
	refused  int64
}

// BridgeStatusChangeListener: the status kept, a hook that lost its set handed it again, and the list built again.
func (self *sidecarListenersAppHost) BridgeStatusChanged(status *BridgeStatus) {
	self.report.Store(sidecarListenersAppReportOf(status))
	self.observeForwarding()
	self.resendIfLost(status)
	self.changed()
}

// Asks for the set again where status shows a hook holding an older set than the newest handed to it (the type's
// comment), once a set; nothing while the device role runs no bridge, which takes no set, and nothing before a set was
// handed.
func (self *sidecarListenersAppHost) resendIfLost(status *BridgeStatus) {
	if status == nil || status.State == "" || status.State == sidecardevice.PostureLegacy.String() {
		return
	}
	listed := self.listedGeneration.Load()
	if listed == 0 || listed <= status.listedGeneration || self.resendAsked.Swap(listed) == listed {
		return
	}
	if self.resend != nil {
		self.resend()
	}
}

// TunnelChangeListener: the VPN state kept, and the list built again, since its badges read it.
func (self *sidecarListenersAppHost) TunnelChanged(tunnelStarted bool) {
	self.tunnel.Store(&tunnelStarted)
	self.observeForwarding()
	self.changed()
}

// The kept status (sidecar.ListenersAppHostArgs.Status): no I/O.
func (self *sidecarListenersAppHost) listenersStatus() *sidecar.ListenersAppStatus {
	if report := self.report.Load(); report != nil {
		return report.status
	}
	return nil
}

// Whether the app's VPN carries the network: its tunnel runs and its device role has left legacy.
func (self *sidecarListenersAppHost) overlay() bool {
	report := self.report.Load()
	started := self.tunnel.Load()
	return started != nil && report != nil && report.overlay(*started)
}

// Keep the observed forwarding transitions aligned with the host's routing decision.
func (self *sidecarListenersAppReport) overlay(started bool) bool {
	return started && self.state != "" && self.state != sidecardevice.PostureLegacy.String()
}

// See sidecar.ListenersHookSink: the device role's listed set, its generation kept first (the type's comment).
func (self *sidecarListenersAppHost) SetListed(set *sidecar.ListenersListedSet, generation uint64) error {
	self.listedGeneration.Store(generation)
	return self.device.setBridgeListedPorts(sidecarListenersDevicePorts(set.Ports()), generation)
}

// See sidecar.ListenersHookSink.
func (self *sidecarListenersAppHost) Remove(ports []sidecar.ListenersListedPort) error {
	return self.device.removeBridgeListedPorts(sidecarListenersDevicePorts(ports))
}

// Ends the device's listeners.
func (self *sidecarListenersAppHost) close() {
	statusSub, tunnelSub := func() (Sub, Sub) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		statusSub, tunnelSub := self.statusSub, self.tunnelSub
		self.statusSub, self.tunnelSub = nil, nil
		return statusSub, tunnelSub
	}()
	if statusSub != nil {
		statusSub.Close()
	}
	if tunnelSub != nil {
		tunnelSub.Close()
	}
}

// What the list reads of a VPN component's status (§26.5's own state), with its posture's word: its overlay addresses,
// each map range and each forward. An entry whose words do not read is left out.
func sidecarListenersAppReportOf(status *BridgeStatus) *sidecarListenersAppReport {
	listenersStatus := &sidecar.ListenersAppStatus{}
	if status == nil {
		return &sidecarListenersAppReport{status: listenersStatus}
	}
	if status.Addresses != nil {
		for _, text := range status.Addresses.getAll() {
			if address, err := netip.ParseAddr(text); err == nil {
				listenersStatus.Addresses = append(listenersStatus.Addresses, address.Unmap())
			}
		}
	}
	if status.Maps != nil {
		for _, bridgeMap := range status.Maps.getAll() {
			if bridgeMap == nil {
				continue
			}
			number, ok := deviceBridgeProtocolNumber(bridgeMap.Protocol)
			target, err := netip.ParseAddr(bridgeMap.Target)
			if !ok || err != nil || bridgeMap.FirstPort < 0 || bridgeMap.LastPort < 0 || bridgeMap.TargetPort < 0 {
				continue
			}
			appMap := &sidecar.ListenersAppMap{
				Protocol:   number,
				FirstPort:  uint32(bridgeMap.FirstPort),
				LastPort:   uint32(bridgeMap.LastPort),
				Target:     target.Unmap(),
				TargetPort: uint32(bridgeMap.TargetPort),
			}
			if 0 < bridgeMap.ExpiresMillis {
				appMap.Until = time.UnixMilli(bridgeMap.ExpiresMillis)
			}
			listenersStatus.Maps = append(listenersStatus.Maps, appMap)
		}
	}
	if status.Forwards != nil {
		for _, forward := range status.Forwards.getAll() {
			if forward == nil {
				continue
			}
			listenersProtocol, port, err := sidecar.ListenersAppPort(int64(forward.Port), forward.Protocol)
			if err != nil {
				continue
			}
			listed := &sidecar.ListenersForward{Protocol: listenersProtocol, Port: port, To: forward.To}
			if forward.Binds != nil {
				for _, text := range forward.Binds.getAll() {
					if bind, err := netip.ParseAddr(text); err == nil {
						listed.Binds = append(listed.Binds, bind.Unmap())
					}
				}
			}
			if 0 < forward.ExpiresMillis {
				listed.Until = time.UnixMilli(forward.ExpiresMillis)
			}
			listenersStatus.Forwards = append(listenersStatus.Forwards, listed)
		}
	}
	report := &sidecarListenersAppReport{status: listenersStatus, state: status.State}
	if status.Networks != nil {
		for i := 0; i < status.Networks.Len(); i++ {
			if row := status.Networks.Get(i); row != nil && row.Hosting {
				report.hosting = true
				report.compiled = max(row.CompileCount, 0)
				report.refused = max(row.CompileRefusedCount, 0)
				break
			}
		}
	}
	return report
}
