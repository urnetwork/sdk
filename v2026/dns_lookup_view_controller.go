//go:build !ios_extension

// View controller for the dns screen's live lookup list (dns_lookup.go). It
// keeps the device's recent lookups inside the window the block action view
// controller keeps for the local traffic list: the same duration and count
// defaults (defaultBlockActionWindowDuration, defaultMaxBlockActions) and the
// same eviction interval (blockActionEvictInterval), shared rather than
// copied, so the two lists always age alike. A screen may narrow either bound
// as it may the block action one. Also what a lookup row shows
// (DescribeDnsLookup), as localization key ids the apps render. All methods
// are safe for concurrent use.
package sdk

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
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
	// oldest first
	dnsLookups []*DnsLookup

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

		dnsLookupsListeners: connect.NewCallbackList[DnsLookupsListener](),
	}
	vc.dnsLookupWindowChangedSub = device.AddDnsLookupWindowChangeListener(vc)

	// subscribed, then seeded from the device: the window as it stands
	vc.DnsLookupWindowChanged(device.GetDnsLookups())

	go connect.HandleError(vc.run, cancel)

	return vc
}

// run evicts expired lookups on the block action view controller's interval,
// so the window advances even while no lookup arrives.
func (self *DnsLookupViewController) run() {
	defer self.cancel()

	for {
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(blockActionEvictInterval):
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
// order (oldest first), in a fresh slice.
func (self *DnsLookupViewController) trimDnsLookupsWithLock(dnsLookups []*DnsLookup) []*DnsLookup {
	windowStartTime := time.Now().Add(-self.windowDuration).UnixMilli()
	windowDnsLookups := make([]*DnsLookup, 0, len(dnsLookups))
	for _, dnsLookup := range dnsLookups {
		if dnsLookup != nil && windowStartTime <= dnsLookup.Time {
			windowDnsLookups = append(windowDnsLookups, dnsLookup)
		}
	}
	if 0 < self.maxDnsLookups && self.maxDnsLookups < len(windowDnsLookups) {
		windowDnsLookups = append([]*DnsLookup{}, windowDnsLookups[len(windowDnsLookups)-self.maxDnsLookups:]...)
	}
	return windowDnsLookups
}

// DnsLookupWindowChangeListener
func (self *DnsLookupViewController) DnsLookupWindowChanged(dnsLookupWindow *DnsLookupWindow) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		var dnsLookups []*DnsLookup
		if dnsLookupWindow != nil && dnsLookupWindow.DnsLookups != nil {
			dnsLookups = dnsLookupWindow.DnsLookups.values
		}
		self.dnsLookups = self.trimDnsLookupsWithLock(dnsLookups)
	}()
	self.dnsLookupsChanged()
}

// A snapshot of the lookups inside the window, oldest first.
func (self *DnsLookupViewController) GetDnsLookups() *DnsLookupList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	dnsLookups := NewDnsLookupList()
	dnsLookups.values = self.trimDnsLookupsWithLock(self.dnsLookups)
	return dnsLookups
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
	}
	return summary
}
