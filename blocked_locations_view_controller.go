//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// The blocked locations screen: the countries the network never exits through,
// and the countries a block can add, as every app draws them.
//
// The candidates are every provider country (GET /network/provider-locations),
// by name, less the ones blocked already, matched by the screen's own query:
// by the server's name and by the name the app shows for the country
// (locations_shown_names.go).
// They do not depend on the location list's search or on its post-quantum
// filter: a country is blocked for every connection the network makes,
// whatever any one device's profile lists.
//
// A block adds the country to the list once the server took it. An unblock
// takes it off at once and puts it back when the server refuses. A failed
// request leaves an error naming the location until the next action or
// ClearError; the app says it in its own words. Every method is safe for
// concurrent use; listeners are called on the goroutine that made the change,
// with no lock held, and read GetSnapshot.
type BlockedLocationsViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	api    *Api

	stateLock sync.Mutex

	blockedLocations []*BlockedLocation
	blockedState     string
	// each read of the blocked list and each change to it takes the next
	// generation; a read applies only when nothing came after it
	blockedGeneration uint64

	// the provider countries, by name; nil before they first load
	countries      []*ConnectLocation
	countriesState string

	candidateQuery string
	// the app's country names: the process's (SetCountryNamer), or a test's
	countryNamer func() CountryNamer

	processing        bool
	errorKind         string
	errorLocationName string

	// the snapshots' versions
	snapshotVersions snapshotVersions

	listeners *connect.CallbackList[BlockedLocationsListener]
}

// The state of the blocked list's read (BlockedLocationsSnapshot.BlockedState).
const (
	BlockedLocationsStateLoading string = "loading"
	BlockedLocationsStateLoaded  string = "loaded"
	BlockedLocationsStateFailed  string = "failed"
)

// The last failed request (BlockedLocationsSnapshot.Error).
const (
	BlockedLocationsErrorNone          string = ""
	BlockedLocationsErrorLoadFailed    string = "load_failed"
	BlockedLocationsErrorBlockFailed   string = "block_failed"
	BlockedLocationsErrorUnblockFailed string = "unblock_failed"
)

// The blocked locations screen as it shows now.
type BlockedLocationsSnapshot struct {
	// the network's blocked locations, by name
	BlockedLocations *BlockedLocationsList
	// the blocked list's read, one of BlockedLocationsState*. The rows stay
	// through a refresh and a failed one.
	BlockedState string
	// the countries a block can add: the provider countries not blocked yet,
	// by name, that match the candidate query
	Candidates *ConnectLocationList
	// what the candidate list says over its rows, one of
	// LocationsFeedNotice*: loading or failed while there are no countries
	// to offer, no results when none match, else none
	CandidatesNotice string
	// a block or an unblock is on its way; another waits for it
	Processing bool
	// the last failed request, one of BlockedLocationsError*
	Error string
	// the location the failed block or unblock named
	ErrorLocationName string
	// later whenever the snapshot changes, its lists alone included
	// (snapshot_versions.go)
	Version int64
}

type BlockedLocationsListener interface {
	BlockedLocationsChanged()
}

// OpenBlockedLocationsViewController opens the blocked locations screen on this
// api, with the network credential it keeps. Start reads the lists. The caller
// closes it; it ends with the api.
func (self *Api) OpenBlockedLocationsViewController() *BlockedLocationsViewController {
	return newBlockedLocationsViewController(self.ctx, self)
}

func newBlockedLocationsViewController(ctx context.Context, api *Api) *BlockedLocationsViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &BlockedLocationsViewController{
		ctx:            cancelCtx,
		cancel:         cancel,
		api:            api,
		blockedState:   BlockedLocationsStateLoading,
		countriesState: BlockedLocationsStateLoading,
		countryNamer:   processCountryNamer,
		listeners:      connect.NewCallbackList[BlockedLocationsListener](),
	}
}

// Start reads the blocked list and the provider countries.
func (self *BlockedLocationsViewController) Start() {
	self.Refresh()
}

func (self *BlockedLocationsViewController) Stop() {}

func (self *BlockedLocationsViewController) Close() {
	self.cancel()
}

func (self *BlockedLocationsViewController) AddBlockedLocationsListener(listener BlockedLocationsListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *BlockedLocationsViewController) changed() {
	if self.ctx.Err() != nil {
		return
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(listener.BlockedLocationsChanged)
	}
}

// Refresh reads the blocked list and the provider countries again. The rows
// on screen stay until the answers replace them.
func (self *BlockedLocationsViewController) Refresh() {
	var generation uint64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.blockedGeneration += 1
		generation = self.blockedGeneration
		self.blockedState = BlockedLocationsStateLoading
		if self.countries == nil {
			self.countriesState = BlockedLocationsStateLoading
		}
	}()
	self.changed()

	self.api.GetNetworkBlockedLocations(connect.NewApiCallback[*GetNetworkBlockedLocationsResult](
		func(result *GetNetworkBlockedLocationsResult, err error) {
			if self.ctx.Err() != nil {
				return
			}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if generation != self.blockedGeneration {
					// a later read or a change answers instead
					return
				}
				if err != nil || result == nil || result.Error != nil {
					// the server never says "none blocked" by failing: keep the
					// rows, and say the read failed
					self.blockedState = BlockedLocationsStateFailed
					self.errorKind = BlockedLocationsErrorLoadFailed
					self.errorLocationName = ""
					return
				}
				var blockedLocations []*BlockedLocation
				if result.BlockedLocations != nil {
					blockedLocations = result.BlockedLocations.getAll()
				}
				self.blockedLocations = sortedBlockedLocations(blockedLocations)
				self.blockedState = BlockedLocationsStateLoaded
			}()
			self.changed()
		},
	))

	// on the controller's lifetime: a close cancels the read
	self.api.getProviderLocations(self.ctx, connect.NewApiCallback[*FindLocationsResult](
		func(result *FindLocationsResult, err error) {
			if self.ctx.Err() != nil {
				return
			}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if err != nil || result == nil {
					// countries already offered stay offered
					if self.countries == nil {
						self.countriesState = BlockedLocationsStateFailed
					}
					return
				}
				self.countries = sortedCountries(GetFilteredLocationsFromResult(result, "").Countries.getAll())
				self.countriesState = BlockedLocationsStateLoaded
			}()
			self.changed()
		},
	))
}

// SetCandidateQuery matches the candidates by name, the server's or the one
// the app shows, as trimmed, without case and without marks. Empty offers
// every candidate.
func (self *BlockedLocationsViewController) SetCandidateQuery(query string) {
	query = strings.TrimSpace(query)
	moved := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.candidateQuery == query {
			return false
		}
		self.candidateQuery = query
		return true
	}()
	if moved {
		self.changed()
	}
}

// Block blocks a candidate country. It joins the blocked list once the server
// took it; a refusal leaves BlockedLocationsErrorBlockFailed. Nothing happens
// while another block or unblock is on its way, for a location blocked
// already, or for one with no location id.
func (self *BlockedLocationsViewController) Block(location *ConnectLocation) {
	if location == nil || location.ConnectLocationId == nil || location.ConnectLocationId.LocationId == nil {
		return
	}
	locationId := location.ConnectLocationId.LocationId
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.processing || self.blockedIndexWithLock(locationId) >= 0 {
			return false
		}
		self.processing = true
		self.errorKind = BlockedLocationsErrorNone
		self.errorLocationName = ""
		return true
	}()
	if !start {
		return
	}
	self.changed()

	args := &NetworkBlockLocationArgs{
		LocationId: locationId,
	}
	self.api.NetworkBlockLocation(args, connect.NewApiCallback[*NetworkBlockLocationResult](
		func(result *NetworkBlockLocationResult, err error) {
			if self.ctx.Err() != nil {
				return
			}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.processing = false
				if err != nil || result == nil || result.Error != nil {
					self.errorKind = BlockedLocationsErrorBlockFailed
					self.errorLocationName = location.Name
					return
				}
				// a read that started before the block predates it
				self.blockedGeneration += 1
				if self.blockedIndexWithLock(locationId) < 0 {
					blockedLocation := &BlockedLocation{
						LocationId:   locationId,
						LocationName: location.Name,
						LocationType: location.LocationType,
						CountryCode:  location.CountryCode,
					}
					self.blockedLocations = sortedBlockedLocations(append(slices.Clone(self.blockedLocations), blockedLocation))
				}
			}()
			self.changed()
		},
	))
}

// Unblock unblocks a blocked location. It leaves the list at once, and comes
// back with BlockedLocationsErrorUnblockFailed when the server refuses.
// Nothing happens while another block or unblock is on its way, or for a
// location not in the list.
func (self *BlockedLocationsViewController) Unblock(location *BlockedLocation) {
	if location == nil || location.LocationId == nil {
		return
	}
	locationId := location.LocationId
	var removed *BlockedLocation
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.processing {
			return
		}
		i := self.blockedIndexWithLock(locationId)
		if i < 0 {
			return
		}
		removed = self.blockedLocations[i]
		self.blockedLocations = slices.Delete(slices.Clone(self.blockedLocations), i, i+1)
		self.blockedGeneration += 1
		self.processing = true
		self.errorKind = BlockedLocationsErrorNone
		self.errorLocationName = ""
	}()
	if removed == nil {
		return
	}
	self.changed()

	args := &NetworkUnblockLocationArgs{
		LocationId: locationId,
	}
	self.api.NetworkUnblockLocation(args, connect.NewApiCallback[*NetworkUnblockLocationResult](
		func(result *NetworkUnblockLocationResult, err error) {
			if self.ctx.Err() != nil {
				return
			}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.processing = false
				if err != nil || result == nil || result.Error != nil {
					self.errorKind = BlockedLocationsErrorUnblockFailed
					self.errorLocationName = removed.LocationName
					self.blockedGeneration += 1
					if self.blockedIndexWithLock(locationId) < 0 {
						self.blockedLocations = sortedBlockedLocations(append(slices.Clone(self.blockedLocations), removed))
					}
				}
			}()
			self.changed()
		},
	))
}

// ClearError forgets the last failed request, once the app has said it.
func (self *BlockedLocationsViewController) ClearError() {
	cleared := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.errorKind == BlockedLocationsErrorNone {
			return false
		}
		self.errorKind = BlockedLocationsErrorNone
		self.errorLocationName = ""
		return true
	}()
	if cleared {
		self.changed()
	}
}

// The candidates are matched after the state is read, with no lock held, since
// the app names the countries.
func (self *BlockedLocationsViewController) GetSnapshot() *BlockedLocationsSnapshot {
	var snapshot *BlockedLocationsSnapshot
	var unblockedCountries []*ConnectLocation
	var countriesLoaded bool
	var countriesFailed bool
	var query string
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		blockedLocations := NewBlockedLocationsList()
		blockedLocations.addAll(self.blockedLocations...)

		for _, country := range self.countries {
			if country.ConnectLocationId != nil && self.blockedIndexWithLock(country.ConnectLocationId.LocationId) >= 0 {
				continue
			}
			unblockedCountries = append(unblockedCountries, country)
		}
		countriesLoaded = self.countries != nil
		countriesFailed = self.countriesState == BlockedLocationsStateFailed
		query = self.candidateQuery

		snapshot = &BlockedLocationsSnapshot{
			BlockedLocations:  blockedLocations,
			BlockedState:      self.blockedState,
			Processing:        self.processing,
			Error:             self.errorKind,
			ErrorLocationName: self.errorLocationName,
		}
	}()

	foldedQuery := foldShownName(query)
	var countryNamer CountryNamer
	if foldedQuery != "" {
		countryNamer = self.countryNamer()
	}
	candidates := NewConnectLocationList()
	for _, country := range unblockedCountries {
		if foldedQuery != "" {
			_, serverNameMatches := shownNameMatchDistance(foldShownName(country.Name), foldedQuery)
			shownName := shownCountryName(countryNamer, &LocationResult{
				Name:         country.Name,
				LocationType: country.LocationType,
				CountryCode:  country.CountryCode,
			})
			_, shownNameMatches := shownNameMatchDistance(shownName, foldedQuery)
			if !serverNameMatches && !shownNameMatches {
				continue
			}
		}
		candidates.Add(country)
	}
	candidatesNotice := LocationsFeedNoticeNone
	switch {
	case !countriesLoaded && countriesFailed:
		candidatesNotice = LocationsFeedNoticeFailed
	case !countriesLoaded:
		candidatesNotice = LocationsFeedNoticeLoading
	case candidates.Len() == 0:
		candidatesNotice = LocationsFeedNoticeNoResults
	}
	snapshot.Candidates = candidates
	snapshot.CandidatesNotice = candidatesNotice

	snapshot.Version = self.snapshotVersions.of(snapshot)
	return snapshot
}

// The index of the blocked location with the id, or -1. Must be called with
// stateLock.
func (self *BlockedLocationsViewController) blockedIndexWithLock(locationId *Id) int {
	if locationId == nil {
		return -1
	}
	return slices.IndexFunc(self.blockedLocations, func(blockedLocation *BlockedLocation) bool {
		return blockedLocation.LocationId != nil && blockedLocation.LocationId.Cmp(locationId) == 0
	})
}

// By name without case, then by id, so the order is the same on every app.
func sortedBlockedLocations(blockedLocations []*BlockedLocation) []*BlockedLocation {
	blockedLocations = slices.DeleteFunc(slices.Clone(blockedLocations), func(blockedLocation *BlockedLocation) bool {
		return blockedLocation == nil
	})
	slices.SortStableFunc(blockedLocations, func(a *BlockedLocation, b *BlockedLocation) int {
		if c := strings.Compare(strings.ToLower(a.LocationName), strings.ToLower(b.LocationName)); c != 0 {
			return c
		}
		return cmpBlockedLocationIds(a.LocationId, b.LocationId)
	})
	return blockedLocations
}

// Ids in order, a missing one first.
func cmpBlockedLocationIds(a *Id, b *Id) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Cmp(b)
}

// By name without case, then by id.
func sortedCountries(countries []*ConnectLocation) []*ConnectLocation {
	countries = slices.Clone(countries)
	slices.SortStableFunc(countries, func(a *ConnectLocation, b *ConnectLocation) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		var aId, bId *Id
		if a.ConnectLocationId != nil {
			aId = a.ConnectLocationId.LocationId
		}
		if b.ConnectLocationId != nil {
			bId = b.ConnectLocationId.LocationId
		}
		return cmpBlockedLocationIds(aId, bId)
	})
	return countries
}
