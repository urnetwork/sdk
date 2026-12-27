//go:build js && !sidecar_page

package sdk

// manage_devices_page_js.go -- the devices page on ur.io: the
// ManageDevicesViewController (manage_devices_pages.go) as the site's page opens
// its controllers (js/account_views.json), with plain values and named fields.
// No device of the network is this browser, so none is this one, and every one
// can be removed.

// One row of the page.
type ManageDevicesPageRow struct {
	ClientId string `json:"client_id"`
	// ManagedDeviceKindDevice or ManagedDeviceKindProxy
	KindId string `json:"kind_id"`
	// the name the person gave it, else its description; may be empty
	Name string `json:"name"`
	// the system and model; may be empty
	Spec      string `json:"spec"`
	Connected bool   `json:"connected"`
	// when it last signed in, 0 when unknown
	LastSeenMillis int64 `json:"last_seen_millis"`
	// its removal is under way
	Removing bool `json:"removing"`
}

type ManageDevicesPageRowList struct {
	exportedList[*ManageDevicesPageRow]
}

// ManageDevicesSnapshot's fields of the same names.
type ManageDevicesPageSnapshot struct {
	Version        int64                     `json:"version"`
	Devices        *ManageDevicesPageRowList `json:"devices"`
	Search         string                    `json:"search"`
	FilterId       string                    `json:"filter_id"`
	ShowsSearch    bool                      `json:"shows_search"`
	HasMore        bool                      `json:"has_more"`
	HasBefore      bool                      `json:"has_before"`
	LoadingMore    bool                      `json:"loading_more"`
	TotalCount     int                       `json:"total_count"`
	ConnectedCount int                       `json:"connected_count"`
	MatchCount     int                       `json:"match_count"`
	CountsMore     bool                      `json:"counts_more"`
	EmptyId        string                    `json:"empty_id"`
	Loaded         bool                      `json:"loaded"`
	Loading        bool                      `json:"loading"`
	// a removal is under way: one runs at a time
	Removing bool   `json:"removing"`
	ErrorId  string `json:"error_id"`
}

type ManageDevicesPageListener interface {
	ManageDevicesPageChanged()
}

type ManageDevicesPage struct {
	vc *ManageDevicesViewController
}

// Opens Account > Devices.
func (self *Api) OpenSidecarManageDevicesViewController() *ManageDevicesPage {
	return &ManageDevicesPage{vc: self.OpenManageDevicesViewController()}
}

func (self *ManageDevicesPage) Start() {
	self.vc.Start()
}

func (self *ManageDevicesPage) Stop() {
	self.vc.Stop()
}

func (self *ManageDevicesPage) Close() {
	self.vc.Close()
}

type manageDevicesPageChanged struct {
	listener ManageDevicesPageListener
}

func (self *manageDevicesPageChanged) ManageDevicesChanged(*ManageDevicesSnapshot) {
	self.listener.ManageDevicesPageChanged()
}

func (self *ManageDevicesPage) AddListener(listener ManageDevicesPageListener) Sub {
	return self.vc.AddManageDevicesListener(&manageDevicesPageChanged{listener: listener})
}

func (self *ManageDevicesPage) GetSnapshot() *ManageDevicesPageSnapshot {
	return self.GetSnapshotSince(0)
}

// Nil when nothing changed since version.
func (self *ManageDevicesPage) GetSnapshotSince(version int64) *ManageDevicesPageSnapshot {
	snapshot := self.vc.GetSnapshot()
	if version != 0 && snapshot.Version == version {
		return nil
	}
	page := &ManageDevicesPageSnapshot{
		Version:        snapshot.Version,
		Devices:        &ManageDevicesPageRowList{},
		Search:         snapshot.Search,
		FilterId:       snapshot.FilterId,
		ShowsSearch:    snapshot.ShowsSearch,
		HasMore:        snapshot.HasMore,
		HasBefore:      snapshot.HasBefore,
		LoadingMore:    snapshot.LoadingMore,
		TotalCount:     snapshot.TotalCount,
		ConnectedCount: snapshot.ConnectedCount,
		MatchCount:     snapshot.MatchCount,
		CountsMore:     snapshot.CountsMore,
		EmptyId:        snapshot.EmptyId,
		Loaded:         snapshot.Loaded,
		Loading:        snapshot.Loading,
		Removing:       snapshot.RemovingClientId != nil,
		ErrorId:        snapshot.ErrorId,
	}
	for _, device := range snapshot.Devices.getAll() {
		page.Devices.Add(&ManageDevicesPageRow{
			ClientId:       device.ClientId.String(),
			KindId:         device.Kind,
			Name:           device.Name,
			Spec:           device.Spec,
			Connected:      device.Connected,
			LastSeenMillis: device.LastSeenTime,
			Removing:       snapshot.RemovingClientId != nil && *snapshot.RemovingClientId == *device.ClientId,
		})
	}
	return page
}

func (self *ManageDevicesPage) Refresh() {
	self.vc.Refresh()
}

func (self *ManageDevicesPage) SetSearch(search string) {
	self.vc.SetSearch(search)
}

func (self *ManageDevicesPage) SetFilter(filterId string) {
	self.vc.SetFilter(filterId)
}

func (self *ManageDevicesPage) LoadMore() {
	self.vc.LoadMore()
}

func (self *ManageDevicesPage) LoadBefore() {
	self.vc.LoadBefore()
}

// Removes a device from the network, once the person said yes to it by name.
func (self *ManageDevicesPage) RemoveDevice(clientId string) error {
	id, err := ParseId(clientId)
	if err != nil {
		return err
	}
	self.vc.RemoveDevice(id)
	return nil
}
