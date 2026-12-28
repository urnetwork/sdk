//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

type FilterLocationsState = string

const (
	LocationsLoading string = "LOCATIONS_LOADING"
	LocationsLoaded  string = "LOCATIONS_LOADED"
	LocationsError   string = "LOCATIONS_ERROR"
)

// What the location list says over its rows (LocationsSnapshot.FeedNotice).
const (
	// the rows answer the query
	LocationsFeedNoticeNone string = "none"
	// the query's answer is on its way, and no rows answer it yet
	LocationsFeedNoticeLoading string = "loading"
	// the query's request failed, and no rows answer it
	LocationsFeedNoticeFailed string = "failed"
	// the query's answer has no rows
	LocationsFeedNoticeNoResults string = "no_results"
)

// One view of the location list, as every app draws it: the rows that show and
// what the list says over them. The rows of the last answer keep showing while
// a new query's answer is on its way, so the list does not blank between
// keystrokes; once that request failed they do not, since they answer another
// query. A failed refresh of the query the rows answer keeps them, with no
// notice: the list is still usable.
type LocationsSnapshot struct {
	// the query the latest request asked, as trimmed
	Query string
	// the latest request's state: LocationsLoading, LocationsLoaded or
	// LocationsError
	State string
	// whether rows show; Locations is nil when they do not
	ShowLocations bool
	// the rows that show: the sections of the last answer
	Locations *FilteredLocations
	// what the list says over the rows, one of LocationsFeedNotice*
	FeedNotice string
	// later whenever the snapshot changes, its rows alone included
	// (snapshot_versions.go)
	Version int64
}

type FilteredLocations struct {
	BestMatches *ConnectLocationList
	Promoted    *ConnectLocationList
	Countries   *ConnectLocationList
	Cities      *ConnectLocationList
	Regions     *ConnectLocationList
	Devices     *ConnectLocationList
	// RegionGroups is Regions and Cities nested for a grouped search result:
	// each region with the cities in it, in Regions order, then (Region nil)
	// the cities whose region is not in the result. Set only when searching,
	// like Regions and Cities; empty otherwise.
	RegionGroups *RegionGroupList
}

// RegionGroup is one region of a search result and the cities in it.
type RegionGroup struct {
	// nil for the group of cities whose region is not in the result; the app
	// labels it (e.g. "Other")
	Region *ConnectLocation
	Cities *ConnectLocationList
}

type RegionGroupList struct {
	exportedList[*RegionGroup]
}

func NewRegionGroupList() *RegionGroupList {
	return &RegionGroupList{
		exportedList: *newExportedList[*RegionGroup](),
	}
}

// groupCitiesByRegion nests sorted cities under sorted regions. A city belongs
// to a region by the region's location id, or by region name when the result
// carries no id. Every city lands in exactly one group.
func groupCitiesByRegion(regions []*ConnectLocation, cities []*ConnectLocation) *RegionGroupList {
	groups := NewRegionGroupList()
	assigned := map[*ConnectLocation]bool{}
	for _, region := range regions {
		var regionId *Id
		if region.ConnectLocationId != nil {
			regionId = region.ConnectLocationId.LocationId
		}
		regionCities := NewConnectLocationList()
		for _, city := range cities {
			if assigned[city] {
				continue
			}
			inRegion := false
			if regionId != nil && city.RegionLocationId != nil {
				inRegion = city.RegionLocationId.Cmp(regionId) == 0
			} else if city.Region != "" && region.Name != "" {
				inRegion = city.Region == region.Name
			}
			if inRegion {
				assigned[city] = true
				regionCities.Add(city)
			}
		}
		groups.Add(&RegionGroup{
			Region: region,
			Cities: regionCities,
		})
	}
	otherCities := NewConnectLocationList()
	for _, city := range cities {
		if !assigned[city] {
			otherCities.Add(city)
		}
	}
	if 0 < otherCities.Len() {
		groups.Add(&RegionGroup{
			Cities: otherCities,
		})
	}
	return groups
}

// type FilteredLocationsStateListener interface {
// 	Update(state FilterLocationsState)
// }

type FilteredLocationsListener interface {
	FilteredLocationsChanged(locations *FilteredLocations, state string)
}

type locationsNotification struct {
	sequenceNumber int64
	locations      *FilteredLocations
	state          FilterLocationsState
}

// The location browse every app's location chooser renders. While the
// device's profile has post-quantum encryption on, every request lists only
// the locations with post-quantum supply (FindLocationsArgs.
// RequireModernProvider), since discovery under it draws only providers that
// negotiate post-quantum encryption, so a location the device could never
// connect to is not offered. A change of the setting asks again with the
// latest filter.
//
// A search also finds a country by the name the app shows for it
// (locations_shown_names.go): the answer gains the countries of the browse
// list, the empty filter's answer, whose shown name matches the query. The
// controller keeps the latest browse list for this, and a search with none
// under the same post-quantum setting asks for it alongside and answers once
// both are back.
//
// A controller without a device (Api.OpenLocationsViewController,
// NewLocationsViewControllerWithApi) has no profile to follow: the app tells
// it the post-quantum setting of the profile it connects with
// (SetPostQuantumEncryption), and a change asks again the same way. So an app
// that holds no device, or whose device lives in another process, lists the
// same locations as one that does.
type LocationsViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device
	// an api-only controller has no device: the browse needs nothing but the
	// network space api, so a host without a device plane (a desktop app with
	// no session, an apple app whose device is in its extension, a browser tab
	// before the extension attaches) runs the same grouping, ordering and
	// filter as every app. Exactly one of device / api is set.
	api *Api

	stateLock sync.Mutex

	nextFilterSequenceNumber int64
	filterCancel             context.CancelFunc
	// the latest request's filter, which a post-quantum change asks again
	filter string
	// whether the profile has post-quantum encryption on: the device's, read
	// when the controller opens and kept by its profile changes, or for an
	// api-only controller the one the app tells (SetPostQuantumEncryption)
	requireModernProvider bool
	// a profile change arrived, so the opening read is no longer current
	requireModernProviderNotified bool
	performanceProfileSub         Sub

	filteredLocations *FilteredLocations
	// the filter of the request that answered filteredLocations
	filteredLocationsFilter string
	filteredLocationState   FilterLocationsState
	notifying               bool
	pendingNotification     *locationsNotification
	// the snapshots' versions
	snapshotVersions snapshotVersions

	// the latest browse list, the empty filter's answer, and the post-quantum
	// setting it was asked under; a search matches its countries by the names
	// the app shows
	browseResult                *FindLocationsResult
	browseRequireModernProvider bool
	// the app's country names: the process's (SetCountryNamer), or a test's
	countryNamer func() CountryNamer

	filteredLocationListeners *connect.CallbackList[FilteredLocationsListener]
	// filteredLocationsStateListeners *connect.CallbackList[FilteredLocationsStateListener]
}

func newLocationsViewController(ctx context.Context, device Device) *LocationsViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &LocationsViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		filteredLocationState: LocationsError,

		countryNamer: processCountryNamer,

		filteredLocationListeners: connect.NewCallbackList[FilteredLocationsListener](),
		// filteredLocationsStateListeners: connect.NewCallbackList[FilteredLocationsStateListener](),
	}
	if device != nil {
		// subscribe before the read: a change in between reaches the listener,
		// which then outranks the read
		vc.performanceProfileSub = device.AddPerformanceProfileChangeListener(
			&locationsViewControllerPerformanceProfileListener{vc: vc},
		)
		requireModernProvider := performanceProfileRequiresModernProvider(device.GetPerformanceProfile())
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			if !vc.requireModernProviderNotified {
				vc.requireModernProvider = requireModernProvider
			}
		}()
	}
	return vc
}

// Whether a device with the profile discovers only post-quantum providers.
func performanceProfileRequiresModernProvider(performanceProfile *PerformanceProfile) bool {
	return performanceProfile != nil && performanceProfile.PostQuantumEncryption
}

// Keeps the controller's post-quantum setting with the device's profile.
type locationsViewControllerPerformanceProfileListener struct {
	vc *LocationsViewController
}

func (self *locationsViewControllerPerformanceProfileListener) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	self.vc.requireModernProviderChanged(performanceProfileRequiresModernProvider(performanceProfile))
}

// A list already asked for under the other setting is asked again, off the
// device's notification goroutine.
func (self *LocationsViewController) requireModernProviderChanged(requireModernProvider bool) {
	repeat := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.requireModernProviderNotified = true
		if self.requireModernProvider == requireModernProvider {
			return
		}
		self.requireModernProvider = requireModernProvider
		repeat = self.ctx.Err() == nil && 0 < self.nextFilterSequenceNumber
	}()
	if repeat {
		go connect.HandleError(self.repeatFilterLocations)
	}
}

// NewLocationsViewControllerWithApi opens the location browse over an api with
// no device. It is the controller every app's location chooser renders, for
// hosts that have a network member jwt but no device yet; the caller owns it
// and must Close it. It lists every location until SetPostQuantumEncryption
// says the profile has post-quantum encryption on.
func NewLocationsViewControllerWithApi(ctx context.Context, api *Api) *LocationsViewController {
	return newLocationsViewControllerWithApi(ctx, api, false)
}

// OpenLocationsViewController opens the location browse on this api alone,
// for an app that holds no device in its own process: a desktop app with no
// session, or an apple app, whose device runs in its network extension. The
// app tells it the post-quantum setting of the profile it connects with
// (SetPostQuantumEncryption); until then it lists as the default profile does
// (DefaultPostQuantumEncryption). The caller closes it; it ends with the api.
func (self *Api) OpenLocationsViewController() *LocationsViewController {
	return newLocationsViewControllerWithApi(self.ctx, self, DefaultPostQuantumEncryption)
}

func newLocationsViewControllerWithApi(ctx context.Context, api *Api, requireModernProvider bool) *LocationsViewController {
	vc := newLocationsViewController(ctx, nil)
	vc.api = api
	vc.requireModernProvider = requireModernProvider
	return vc
}

// SetPostQuantumEncryption tells a controller without a device whether the
// profile the app connects with has post-quantum encryption on. While it is
// on, the list holds only the locations with post-quantum supply, and a change
// asks again with the latest filter. A controller with a device follows the
// device's profile and ignores it.
func (self *LocationsViewController) SetPostQuantumEncryption(postQuantumEncryption bool) {
	if self.device != nil {
		return
	}
	self.requireModernProviderChanged(postQuantumEncryption)
}

func (self *LocationsViewController) getApi() *Api {
	if self.api != nil {
		return self.api
	}
	return self.device.GetApi()
}

func (self *LocationsViewController) Start() {
	go connect.HandleError(func() {
		self.FilterLocations("")
	})
}

func (self *LocationsViewController) Stop() {}

func (self *LocationsViewController) Close() {
	if self.device != nil {
		deviceLog(self.device).Info("[lcvc]close")
	}

	self.cancel()
	if self.performanceProfileSub != nil {
		self.performanceProfileSub.Close()
	}
}

// func (self *LocationsViewController) GetLocations() *ConnectLocationList {
// 	return self.locations
// }

func (self *LocationsViewController) GetFilteredLocations() *FilteredLocations {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.filteredLocations
}

func (self *LocationsViewController) GetFilteredLocationState() FilterLocationsState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.filteredLocationState
}

// GetSnapshot returns the list as it shows now: its rows and its notice (see
// LocationsSnapshot). The filtered locations listener says when it changed.
func (self *LocationsViewController) GetSnapshot() *LocationsSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	snapshot := &LocationsSnapshot{
		Query: self.filter,
		State: self.filteredLocationState,
	}
	requested := 0 < self.nextFilterSequenceNumber
	locations := self.filteredLocations
	hasRows := locations != nil && filteredLocationsHaveRows(locations)
	if requested && locations != nil && self.filteredLocationsFilter == self.filter {
		// the rows answer the query, while a refresh is on its way and after
		// one failed too
		snapshot.ShowLocations = true
		if hasRows {
			snapshot.FeedNotice = LocationsFeedNoticeNone
		} else {
			snapshot.FeedNotice = LocationsFeedNoticeNoResults
		}
	} else if !requested || self.filteredLocationState != LocationsError {
		// the answer is on its way: the rows of another query keep showing
		snapshot.ShowLocations = hasRows
		snapshot.FeedNotice = LocationsFeedNoticeLoading
	} else {
		snapshot.FeedNotice = LocationsFeedNoticeFailed
	}
	if snapshot.ShowLocations {
		snapshot.Locations = locations
	}
	snapshot.Version = self.snapshotVersions.of(snapshot)
	return snapshot
}

// Whether a list has a row in the sections the apps draw.
func filteredLocationsHaveRows(locations *FilteredLocations) bool {
	for _, list := range []*ConnectLocationList{
		locations.BestMatches,
		locations.Countries,
		locations.Regions,
		locations.Cities,
		locations.Devices,
	} {
		if list != nil && 0 < list.Len() {
			return true
		}
	}
	return false
}

func (self *LocationsViewController) filteredLocationsChanged(sequenceNumber int64, locations *FilteredLocations, state FilterLocationsState) {
	self.stateLock.Lock()
	if self.ctx.Err() != nil || self.nextFilterSequenceNumber != sequenceNumber {
		self.stateLock.Unlock()
		return
	}
	// A slow listener cannot accumulate requests or let a replacement event
	// overtake the callback already running. Keep only the newest pending
	// snapshot; a reentrant FilterLocations call enqueues and returns.
	self.pendingNotification = &locationsNotification{sequenceNumber, locations, state}
	if self.notifying {
		self.stateLock.Unlock()
		return
	}
	self.notifying = true
	for self.pendingNotification != nil {
		notification := self.pendingNotification
		self.pendingNotification = nil
		self.stateLock.Unlock()
		for _, listener := range self.filteredLocationListeners.Get() {
			self.stateLock.Lock()
			current := self.ctx.Err() == nil && self.nextFilterSequenceNumber == notification.sequenceNumber
			self.stateLock.Unlock()
			if !current {
				break
			}
			connect.HandleError(func() {
				listener.FilteredLocationsChanged(notification.locations, notification.state)
			})
		}
		self.stateLock.Lock()
	}
	self.notifying = false
	self.stateLock.Unlock()
}

func (self *LocationsViewController) AddFilteredLocationsListener(listener FilteredLocationsListener) Sub {
	callbackId := self.filteredLocationListeners.Add(listener)
	return newSub(func() {
		self.filteredLocationListeners.Remove(callbackId)
	})
}

// func (self *LocationsViewController) filterLocationsStateChanged(state FilterLocationsState) {
// 	for _, listener := range self.filteredLocationsStateListeners.Get() {
// 		connect.HandleError(func() {
// 			listener.Update(state)
// 		})
// 	}
// }

// func (self *LocationsViewController) AddFilteredLocationsStateListener(listener FilteredLocationsStateListener) Sub {
// 	callbackId := self.filteredLocationsStateListeners.Add(listener)
// 	return newSub(func() {
// 		self.filteredLocationsStateListeners.Remove(callbackId)
// 	})
// }

// FilterLocations asks for the list of a filter, as trimmed, always.
func (self *LocationsViewController) FilterLocations(filter string) {
	self.filterLocations(strings.TrimSpace(filter), false, false)
}

// SetQuery asks for the list of a query when it moved from the latest
// request's, as trimmed, or the latest request failed. Each showing of the
// list sets its query; since nothing retries a failed request by itself, that
// showing is the retry. A query the controller answers or is asking for asks
// nothing.
func (self *LocationsViewController) SetQuery(query string) {
	self.filterLocations(strings.TrimSpace(query), false, true)
}

// Asks again with the latest request's filter, under the current
// post-quantum setting.
func (self *LocationsViewController) repeatFilterLocations() {
	self.filterLocations("", true, false)
}

// The filter a repeat asks with is read in the same locked scope that orders
// the request, so a repeat never replaces a newer filter with an older one.
// `ifMoved` asks only when the filter moved or the latest request failed.
func (self *LocationsViewController) filterLocations(filter string, repeat bool, ifMoved bool) {
	self.stateLock.Lock()
	if self.ctx.Err() != nil {
		self.stateLock.Unlock()
		return
	}
	if repeat {
		filter = self.filter
	}
	if ifMoved && 0 < self.nextFilterSequenceNumber && self.filter == filter &&
		self.filteredLocationState != LocationsError {
		self.stateLock.Unlock()
		return
	}
	self.filter = filter
	requireModernProvider := self.requireModernProvider
	var browse *FindLocationsResult
	if self.browseResult != nil && self.browseRequireModernProvider == requireModernProvider {
		browse = self.browseResult
	}
	previousCancel := self.filterCancel
	requestCtx, cancel := context.WithCancel(self.ctx)
	self.filterCancel = cancel
	self.nextFilterSequenceNumber++
	filterSequenceNumber := self.nextFilterSequenceNumber
	self.filteredLocationState = LocationsLoading
	snapshotLocations := self.filteredLocations
	self.stateLock.Unlock()
	if previousCancel != nil {
		previousCancel()
	}

	self.filteredLocationsChanged(filterSequenceNumber, snapshotLocations, LocationsLoading)

	// a search matches the browse list's countries by the names the app
	// shows: the list the controller holds, else one asked for alongside
	var countryNamer CountryNamer
	if filter != "" {
		countryNamer = self.countryNamer()
	}
	var browseResults chan *FindLocationsResult
	if countryNamer != nil && browse == nil {
		browseResults = make(chan *FindLocationsResult, 1)
		self.requestLocations(requestCtx, "", requireModernProvider, FindLocationsCallback(connect.NewApiCallback[*FindLocationsResult](
			func(result *FindLocationsResult, err error) {
				if err != nil {
					result = nil
				}
				if result != nil {
					self.setBrowseResult(result, requireModernProvider)
				}
				browseResults <- result
			},
		)))
	}

	callback := FindLocationsCallback(connect.NewApiCallback[*FindLocationsResult](
		func(result *FindLocationsResult, err error) {
			defer cancel()
			if err == nil && result != nil && countryNamer != nil {
				if browseResults != nil {
					select {
					case browse = <-browseResults:
					case <-requestCtx.Done():
					}
				}
				result = withShownNameCountries(result, browse, filter, countryNamer)
			}
			update := false
			var notifyLocations *FilteredLocations
			var notifyState FilterLocationsState
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				// A transport can return after cancellation. Only the latest
				// requested query may change this controller's rows or state.
				if requestCtx.Err() == nil && self.nextFilterSequenceNumber == filterSequenceNumber {
					self.filterCancel = nil
					update = true
					if err == nil && result != nil {
						self.setFilteredLocationsFromResult(result, filter)
						if filter == "" {
							self.browseResult = result
							self.browseRequireModernProvider = requireModernProvider
						}
					} else {
						self.filteredLocationState = LocationsError
						// Keep the last successful rows available during an outage.
					}
					notifyLocations = self.filteredLocations
					notifyState = self.filteredLocationState
				}
			}()
			if update {
				self.filteredLocationsChanged(filterSequenceNumber, notifyLocations, notifyState)
			}
		},
	))

	self.requestLocations(requestCtx, filter, requireModernProvider, callback)
}

// Asks for the list of a filter under a post-quantum setting.
func (self *LocationsViewController) requestLocations(ctx context.Context, filter string, requireModernProvider bool, callback FindLocationsCallback) {
	if requireModernProvider {
		// the post-quantum list, for the initial browse and a search alike
		findLocations := &FindLocationsArgs{
			Query:                 filter,
			RequireModernProvider: true,
		}
		self.getApi().findProviderLocations(ctx, findLocations, callback)
	} else if filter == "" {
		self.getApi().getProviderLocations(ctx, callback)
	} else {
		findLocations := &FindLocationsArgs{
			Query: filter,
		}
		self.getApi().findProviderLocations(ctx, findLocations, callback)
	}
}

// Keeps a browse list a search asked for alongside, for the searches after it.
func (self *LocationsViewController) setBrowseResult(result *FindLocationsResult, requireModernProvider bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.browseResult = result
	self.browseRequireModernProvider = requireModernProvider
}

// must be called with the state lock
// func (self *LocationsViewController) setFilteredLocationState(state FilterLocationsState) {
// 	self.filteredLocationState = state
// }

func GetFilteredLocationsFromResult(result *FindLocationsResult, filter string) *FilteredLocations {
	var bestMatch []*ConnectLocation
	var promoted []*ConnectLocation
	var countries []*ConnectLocation
	var cities []*ConnectLocation
	var regions []*ConnectLocation
	var devices []*ConnectLocation

	for i := 0; i < result.Groups.Len(); i += 1 {
		groupResult := result.Groups.Get(i)

		location := &ConnectLocation{
			ConnectLocationId: &ConnectLocationId{
				LocationGroupId: groupResult.LocationGroupId,
			},
			Name:          groupResult.Name,
			ProviderCount: int32(groupResult.ProviderCount),
			Promoted:      groupResult.Promoted,
			MatchDistance: int32(groupResult.MatchDistance),
		}

		if groupResult.MatchDistance == 0 && filter != "" {
			bestMatch = append(bestMatch, location)
		} else if groupResult.Promoted {
			promoted = append(promoted, location)
		}
	}

	for i := 0; i < result.Locations.Len(); i += 1 {
		locationResult := result.Locations.Get(i)

		location := &ConnectLocation{
			ConnectLocationId: &ConnectLocationId{
				LocationId: locationResult.LocationId,
			},
			LocationType:      locationResult.LocationType,
			Name:              locationResult.Name,
			City:              locationResult.City,
			Region:            locationResult.Region,
			Country:           locationResult.Country,
			CountryCode:       locationResult.CountryCode,
			CityLocationId:    locationResult.CityLocationId,
			RegionLocationId:  locationResult.RegionLocationId,
			CountryLocationId: locationResult.CountryLocationId,
			ProviderCount:     int32(locationResult.ProviderCount),
			MatchDistance:     int32(locationResult.MatchDistance),
			Stable:            locationResult.Stable,
			StrongPrivacy:     locationResult.StrongPrivacy,
		}

		if location.MatchDistance == 0 && filter != "" {
			bestMatch = append(bestMatch, location)
		} else {

			if location.LocationType == LocationTypeCountry {
				countries = append(countries, location)
			}

			// only show cities when searching
			if location.LocationType == LocationTypeCity && filter != "" {
				cities = append(cities, location)
			}

			// only show regions when searching
			if location.LocationType == LocationTypeRegion && filter != "" {
				regions = append(regions, location)
			}

		}

	}

	for i := 0; i < result.Devices.Len(); i += 1 {
		locationDeviceResult := result.Devices.Get(i)

		location := &ConnectLocation{
			ConnectLocationId: &ConnectLocationId{
				ClientId: locationDeviceResult.ClientId,
			},
			Name: locationDeviceResult.DeviceName,
		}
		devices = append(devices, location)
	}

	slices.SortStableFunc(bestMatch, cmpConnectLocations)
	slices.SortStableFunc(promoted, cmpConnectLocations)
	slices.SortStableFunc(countries, cmpConnectLocations)
	slices.SortStableFunc(cities, cmpConnectLocations)
	slices.SortStableFunc(regions, cmpConnectLocations)

	exportedBestMatches := NewConnectLocationList()
	exportedBestMatches.addAll(bestMatch...)

	exportedPromoted := NewConnectLocationList()
	exportedPromoted.addAll(promoted...)

	exportedCountries := NewConnectLocationList()
	exportedCountries.addAll(countries...)

	exportedCities := NewConnectLocationList()
	exportedCities.addAll(cities...)

	exportedRegions := NewConnectLocationList()
	exportedRegions.addAll(regions...)

	exportedDevices := NewConnectLocationList()
	exportedDevices.addAll(devices...)

	filteredLocations := &FilteredLocations{
		BestMatches:  exportedBestMatches,
		Promoted:     exportedPromoted,
		Countries:    exportedCountries,
		Cities:       exportedCities,
		Regions:      exportedRegions,
		Devices:      exportedDevices,
		RegionGroups: groupCitiesByRegion(regions, cities),
	}

	return filteredLocations
}

// must be called with the state lock
func (self *LocationsViewController) setFilteredLocationsFromResult(result *FindLocationsResult, filter string) {
	filteredLocations := GetFilteredLocationsFromResult(result, filter)

	self.filteredLocations = filteredLocations
	self.filteredLocationsFilter = filter
	self.filteredLocationState = LocationsLoaded

}

func cmpConnectLocations(a *ConnectLocation, b *ConnectLocation) int {
	// sort locations
	// - provider count descending
	// - name

	if a == b {
		return 0
	}

	if (a.MatchDistance <= 1) != (b.MatchDistance <= 1) {
		if a.MatchDistance <= 1 {
			return -1
		} else {
			return 1
		}
	}

	// provider count descending
	if a.ProviderCount != b.ProviderCount {
		if a.ProviderCount < b.ProviderCount {
			return 1
		} else {
			return -1
		}
	}

	if a.Name != b.Name {
		if a.Name < b.Name {
			return -1
		} else {
			return 1
		}
	}

	return a.ConnectLocationId.Cmp(b.ConnectLocationId)

}

/**
 * Code is usually the country code which maps to a color hex.
 * If the location is not a country, we just need a unique string that represents the location
 * ie locationId.toString()
 */
func (vc *LocationsViewController) GetColorHex(code string) string {
	return GetColorHex(code)
}
