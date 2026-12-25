//go:build !ios_extension && !sidecar_page

// View controller for the dns screen's live lookup list (dns_lookup.go). It
// keeps the device's recent lookups inside the window the block action view
// controller keeps for the local traffic list: the same duration and count
// defaults (defaultBlockActionWindowDuration, defaultMaxBlockActions) and the
// same eviction interval (blockActionEvictInterval), shared rather than
// copied, so the two lists always age alike. A screen may narrow either bound
// as it may the block action one. While the app's list is scrolled away from
// the top of its lookups (SetAtTop) it holds still under the reader, and the
// newer lookups are counted for its "N new" pill (PendingCount), as the
// contract details list does. Also what a lookup row shows
// (DescribeDnsLookup), as localization key ids the apps render. All methods
// are safe for concurrent use.
package sdk

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The localization key ids of a lookup row (DnsLookupSummary). The source
// keys of a selection are the picker's (dns_presets_ui.go).
const (
	dnsLookupKeyNoRecords      = "dns_lookup_no_records"
	dnsLookupKeyBlocked        = "dns_lookup_blocked"
	dnsLookupKeyFailed         = "dns_lookup_failed"
	dnsLookupKeyTruncated      = "dns_lookup_truncated"
	dnsLookupKeySourceFailover = "dns_lookup_source_failover"
	dnsLookupKeySourceLocal    = "dns_lookup_source_local"
	dnsLookupKeySourceFallback = "fast_dns_on_connect"
	dnsLookupKeySourceBlocker  = "dns_builtin_blocker_label"
	// the split rule mode's own words: the name bypassed the VPN
	dnsLookupKeySourceNative = "bypass_vpn"
)

type DnsLookupsListener interface {
	DnsLookupsChanged()
}

type DnsLookupViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	stateLock sync.Mutex

	dnsLookupWindowChangedSub Sub

	windowDuration time.Duration
	// keep at most this many of the most recent lookups
	maxDnsLookups int
	// oldest first: the ones the list shows, then the pending ones
	dnsLookups     []*DnsLookup
	dnsLookupsRead openingRead

	// the app's list is at the top of its lookups
	atTop bool
	// away from the top, the newest lookup the list shows: the ones after it
	// are pending. Empty when the list had none to hold.
	heldDnsLookupId string

	// the list's top moved: the run loop tells the listeners
	atTopNotify chan struct{}

	dnsLookupsListeners *connect.CallbackList[DnsLookupsListener]
}

func newDnsLookupViewController(ctx context.Context, device Device) *DnsLookupViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &DnsLookupViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		windowDuration: defaultBlockActionWindowDuration,
		maxDnsLookups:  defaultMaxBlockActions,
		dnsLookups:     []*DnsLookup{},

		atTop:       true,
		atTopNotify: make(chan struct{}, 1),

		dnsLookupsListeners: connect.NewCallbackList[DnsLookupsListener](),
	}
	vc.dnsLookupWindowChangedSub = device.AddDnsLookupWindowChangeListener(vc)

	// subscribed, then seeded from the device: the window as it stands, unless
	// the listener has heard a newer one
	vc.setDnsLookupWindow(device.GetDnsLookups(), false)

	go connect.HandleError(vc.run, cancel)

	return vc
}

// run evicts expired lookups on the block action view controller's interval,
// so the window advances even while no lookup arrives, and tells the listeners
// when the list's top moved (SetAtTop), never in the app's own call.
func (self *DnsLookupViewController) run() {
	defer self.cancel()

	evictTicker := time.NewTicker(blockActionEvictInterval)
	defer evictTicker.Stop()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.atTopNotify:
			self.dnsLookupsChanged()
			continue
		case <-evictTicker.C:
		}

		evicted := false
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			dnsLookups := self.trimDnsLookupsWithLock(self.dnsLookups)
			if len(dnsLookups) != len(self.dnsLookups) {
				self.dnsLookups = dnsLookups
				evicted = true
			}
		}()
		if evicted {
			self.dnsLookupsChanged()
		}
	}
}

// must be called with `stateLock`.
// The lookups inside the window, capped to the most recent maxDnsLookups, in
// order (oldest first), in a fresh slice. While the list is away from its top
// the cap counts the lookups it shows and the pending ones apart, so that a
// newer lookup never takes a row from under the reader; only age does.
func (self *DnsLookupViewController) trimDnsLookupsWithLock(dnsLookups []*DnsLookup) []*DnsLookup {
	windowStartTime := time.Now().Add(-self.windowDuration).UnixMilli()
	windowDnsLookups := make([]*DnsLookup, 0, len(dnsLookups))
	for _, dnsLookup := range dnsLookups {
		if dnsLookup != nil && windowStartTime <= dnsLookup.Time {
			windowDnsLookups = append(windowDnsLookups, dnsLookup)
		}
	}
	shownCount := self.shownCountWithLock(windowDnsLookups)
	shown := self.capDnsLookupsWithLock(windowDnsLookups[:shownCount])
	pending := self.capDnsLookupsWithLock(windowDnsLookups[shownCount:])
	return append(append([]*DnsLookup{}, shown...), pending...)
}

// must be called with `stateLock`.
// The most recent maxDnsLookups of dnsLookups.
func (self *DnsLookupViewController) capDnsLookupsWithLock(dnsLookups []*DnsLookup) []*DnsLookup {
	if 0 < self.maxDnsLookups && self.maxDnsLookups < len(dnsLookups) {
		return dnsLookups[len(dnsLookups)-self.maxDnsLookups:]
	}
	return dnsLookups
}

// must be called with `stateLock`.
// How many of dnsLookups, from the oldest, the list shows; the rest are
// pending. At the top it shows them all. Away from it, it shows up to the
// newest it held; once that one has aged out, so has every lookup it showed,
// and it holds at the newest there is, so that the list never stays empty
// behind the pill.
func (self *DnsLookupViewController) shownCountWithLock(dnsLookups []*DnsLookup) int {
	if self.atTop {
		return len(dnsLookups)
	}
	if self.heldDnsLookupId != "" {
		for i := len(dnsLookups) - 1; 0 <= i; i -= 1 {
			if dnsLookupIdString(dnsLookups[i]) == self.heldDnsLookupId {
				return i + 1
			}
		}
	}
	self.holdDnsLookupsWithLock(dnsLookups)
	return len(dnsLookups)
}

// must be called with `stateLock`.
// Holds the list at the newest of dnsLookups.
func (self *DnsLookupViewController) holdDnsLookupsWithLock(dnsLookups []*DnsLookup) {
	self.heldDnsLookupId = ""
	if 0 < len(dnsLookups) {
		self.heldDnsLookupId = dnsLookupIdString(dnsLookups[len(dnsLookups)-1])
	}
}

func dnsLookupIdString(dnsLookup *DnsLookup) string {
	if dnsLookup == nil || dnsLookup.DnsLookupId == nil {
		return ""
	}
	return dnsLookup.DnsLookupId.String()
}

// DnsLookupWindowChangeListener
func (self *DnsLookupViewController) DnsLookupWindowChanged(dnsLookupWindow *DnsLookupWindow) {
	self.setDnsLookupWindow(dnsLookupWindow, true)
}

// Takes the device's lookups, from the listener or from the opening read.
func (self *DnsLookupViewController) setDnsLookupWindow(dnsLookupWindow *DnsLookupWindow, heard bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.dnsLookupsRead.applies(heard) {
			return
		}
		var dnsLookups []*DnsLookup
		if dnsLookupWindow != nil && dnsLookupWindow.DnsLookups != nil {
			dnsLookups = dnsLookupWindow.DnsLookups.values
		}
		self.dnsLookups = self.trimDnsLookupsWithLock(dnsLookups)
	}()
	self.dnsLookupsChanged()
}

// A snapshot of the lookups the list shows, oldest first: all of those inside
// the window at the list's top, and without the pending ones away from it
// (SetAtTop).
func (self *DnsLookupViewController) GetDnsLookups() *DnsLookupList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	windowDnsLookups := self.trimDnsLookupsWithLock(self.dnsLookups)
	dnsLookups := NewDnsLookupList()
	dnsLookups.values = windowDnsLookups[:self.shownCountWithLock(windowDnsLookups)]
	return dnsLookups
}

// Reports whether the app's list is at the top of its lookups, where it
// starts. Away from the top the list holds still, so that the rows under the
// reader do not move: GetDnsLookups keeps the lookups the list had, less the
// ones that age out, and PendingCount counts the newer ones. Back at the top
// it shows them all. The listeners hear of a change.
func (self *DnsLookupViewController) SetAtTop(atTop bool) {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.atTop == atTop {
			return
		}
		changed = true
		if !atTop {
			// what the list shows now, at the top
			self.holdDnsLookupsWithLock(self.trimDnsLookupsWithLock(self.dnsLookups))
		}
		self.atTop = atTop
		self.dnsLookups = self.trimDnsLookupsWithLock(self.dnsLookups)
	}()
	if changed {
		select {
		case self.atTopNotify <- struct{}{}:
		default:
		}
	}
}

// The lookups that came while the list is away from its top and that it does
// not show yet (SetAtTop): the count of the "N new" pill, 0 at the top.
func (self *DnsLookupViewController) PendingCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	windowDnsLookups := self.trimDnsLookupsWithLock(self.dnsLookups)
	return len(windowDnsLookups) - self.shownCountWithLock(windowDnsLookups)
}

func (self *DnsLookupViewController) SetWindowDurationSeconds(seconds int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.windowDuration = time.Duration(seconds) * time.Second
}

func (self *DnsLookupViewController) GetWindowDurationSeconds() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return int(self.windowDuration / time.Second)
}

// Caps how many of the most recent lookups are kept, beside the window's
// duration. Non-positive disables the count cap; the device's window still
// bounds the lookups.
func (self *DnsLookupViewController) SetMaxDnsLookups(maxDnsLookups int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.maxDnsLookups = maxDnsLookups
}

func (self *DnsLookupViewController) GetMaxDnsLookups() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.maxDnsLookups
}

func (self *DnsLookupViewController) dnsLookupsChanged() {
	for _, listener := range self.dnsLookupsListeners.Get() {
		connect.HandleError(func() {
			listener.DnsLookupsChanged()
		})
	}
}

func (self *DnsLookupViewController) AddDnsLookupsListener(listener DnsLookupsListener) Sub {
	callbackId := self.dnsLookupsListeners.Add(listener)
	return newSub(func() {
		self.dnsLookupsListeners.Remove(callbackId)
	})
}

func (self *DnsLookupViewController) Start() {}

func (self *DnsLookupViewController) Stop() {}

func (self *DnsLookupViewController) Close() {
	deviceLog(self.device).Info("[dlvc]close")
	self.cancel()
	self.dnsLookupWindowChangedSub.Close()
}

// What a lookup row shows besides its name, type, time and latency, as
// localization key ids the apps render. A cached or stale answer is tagged
// from DnsLookup.Cached and Stale.
type DnsLookupSummary struct {
	// the result, when the row shows no addresses: dns_lookup_no_records,
	// dns_lookup_blocked, dns_lookup_failed or dns_lookup_truncated. Empty
	// for an answer, which shows its Addrs, or its Rcode when it carried
	// records but no address.
	ResultKey string
	// who answered, empty when nothing did: the selected preset's name key
	// (dns_preset_name_*) with SourceNameProvider as {provider},
	// dns_provider_default, dns_provider_custom, dns_provider_regional with
	// SourceCountryCode's name as {country}, dns_lookup_source_failover,
	// fast_dns_on_connect, dns_builtin_blocker_label or
	// dns_lookup_source_local
	SourceKey          string
	SourceNameProvider string
	SourceCountryCode  string
}

// What a lookup row shows (DnsLookupSummary). Never nil.
func DescribeDnsLookup(dnsLookup *DnsLookup) *DnsLookupSummary {
	summary := &DnsLookupSummary{}
	if dnsLookup == nil {
		return summary
	}
	switch dnsLookup.Result {
	case DnsLookupResultNoRecords:
		summary.ResultKey = dnsLookupKeyNoRecords
	case DnsLookupResultBlocked:
		summary.ResultKey = dnsLookupKeyBlocked
	case DnsLookupResultFailed:
		summary.ResultKey = dnsLookupKeyFailed
	case DnsLookupResultTruncated:
		summary.ResultKey = dnsLookupKeyTruncated
	}
	switch dnsLookup.Source {
	case DnsLookupSourceResolver:
		presetId := dnsLookup.PresetId
		switch {
		case presetId == "":
			summary.SourceKey = dnsProviderKeyCustom
		case strings.HasPrefix(presetId, DnsPresetIdRegionalPrefix):
			summary.SourceKey = dnsProviderKeyRegional
			summary.SourceCountryCode = strings.TrimPrefix(presetId, DnsPresetIdRegionalPrefix)
		default:
			// a preset this release no longer offers resolves as URnetwork's
			// default, as its stored selection does
			if preset := GetDnsPreset(presetId); preset != nil {
				summary.SourceKey = preset.NameKey
				summary.SourceNameProvider = preset.NameProvider
			} else {
				summary.SourceKey = dnsProviderKeyDefault
			}
		}
	case DnsLookupSourceFailover:
		summary.SourceKey = dnsLookupKeySourceFailover
	case DnsLookupSourceFallback:
		summary.SourceKey = dnsLookupKeySourceFallback
	case DnsLookupSourceBlocker:
		summary.SourceKey = dnsLookupKeySourceBlocker
	case DnsLookupSourceLocal:
		summary.SourceKey = dnsLookupKeySourceLocal
	case DnsLookupSourceNative:
		summary.SourceKey = dnsLookupKeySourceNative
	}
	return summary
}
