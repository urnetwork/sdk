//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_view_controller.go -- Account › Bridge (DESIGN-UI.md's BR1 to
// BR3): every device with what it offers, one device's endpoints or everyone's,
// and what this device tells the others of itself.
//
//   - One read of the network's lists serves every part. A change that is told
//     while one runs is one more read after it, however many are told.
//   - Changes are followed, and the devices asked live, once the person has
//     acknowledged what publishing tells others, and never before. What is
//     acknowledged is the text the person opened: another one is asked for again.
//     A page publishes nothing, so it follows them at once.
//   - An address is copied, and a link opened, only once the lists were read again
//     and hold that endpoint as it is shown.
//   - Hiding is done at once. Showing something again tells others of it, so it is
//     confirmed. Either is made only on what the person was shown.

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/sidecar"
)

// Whether the page follows the network (SidecarBridgeLive.StateId).
const (
	SidecarBridgeLiveLoading = "loading"
	SidecarBridgeLiveOn      = "live"
	// the person has not acknowledged what publishing tells others
	SidecarBridgeLiveReview = "review"
	// that is an Owner's or Admin's to acknowledge, for the network
	SidecarBridgeLiveNetwork = "network"
	// it could not be read
	SidecarBridgeLiveUnknown = "unknown"
)

// What is done with an endpoint (SidecarBridgeUse.ActId).
const (
	SidecarBridgeUseCopy = "copy"
	SidecarBridgeUseOpen = "open"
)

// Where a use, or a change of this device, is.
const (
	SidecarBridgeStepConfirm = "confirm"
	SidecarBridgeStepWorking = "working"
	SidecarBridgeStepDone    = "done"
	// what was shown is not what is true now: it is shown as it is
	SidecarBridgeStepChanged = "changed"
	SidecarBridgeStepFailed  = "failed"
)

// What is changed of this device (SidecarBridgeLocalChange.ActId).
const (
	SidecarBridgeActHideDevice = "hide_device"
	SidecarBridgeActHidePort   = "hide_port"
	SidecarBridgeActLabel      = "label"
	// lets this computer tell its list for the first time
	SidecarBridgeActConfirmDevice = "confirm_device"
)

// The disclosure of what publishing tells others.
const SidecarBridgeDisclosureId = "listeners:publish"

type sidecarBridgeSettings struct {
	List *sidecarListSettings
	// The least time between two reads that nobody asked for. An answer of a
	// large network is megabytes, and a program that starts opens many ports.
	ReadInterval time.Duration
	// how long a search waits for the next letter
	QueryWait time.Duration
	// the most characters of a search
	QueryRuneCount int
	// how often an enclave on its way to another state is asked for
	EnclaveInterval time.Duration
	// how often the price beside New enclave is asked for while the page is shown
	OfferInterval time.Duration
	// how often the enclave whose page is open is asked for its way to the internet:
	// until it has the chosen one, and after that
	InternetInterval     time.Duration
	InternetRestInterval time.Duration
	// how often a request for access that waits is looked at while its page is shown
	AccessInterval time.Duration
}

func defaultSidecarBridgeSettings() *sidecarBridgeSettings {
	list := defaultSidecarListSettings()
	// the rows come from memory, once for each read
	list.RefreshInterval = 0
	return &sidecarBridgeSettings{
		List:           list,
		ReadInterval:   time.Second,
		QueryWait:      200 * time.Millisecond,
		QueryRuneCount: 200,
		// a machine takes a minute or two to start
		EnclaveInterval: 2 * time.Second,
		OfferInterval:   time.Minute,
		// it takes a choice up within half a minute
		InternetInterval:     5 * time.Second,
		InternetRestInterval: time.Minute,
		AccessInterval:       10 * time.Second,
	}
}

// Whether a device's ports can get public names (SidecarBridgeDeviceRow.PublishNameId),
// "" for a device that shows nothing of it.
const (
	SidecarBridgePublishNameCan = "can"
	// an enclave of this person's that isn't running: its ports have none until it does
	SidecarBridgePublishNameEnclave = "enclave"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarBridgeViewListener interface {
	BridgeChanged()
}

// One device with what it offers. Its names are the device's own words.
type SidecarBridgeDeviceRow struct {
	// names it in an action. A device's sidecar id, or for an enclave of this
	// person's its own, which it has before it has a device
	Key         string `json:"key"`
	Version     int64  `json:"version"`
	Name        string `json:"name"`
	PrivateName string `json:"private_name"`
	Address     string `json:"address"`
	// this_device, own, member or tagged
	WhoseId string `json:"whose_id"`
	// a SidecarBridgeStatus* value
	StatusId string `json:"status_id"`
	// for one that waits: disclosure, device or network_ack, "" for not known
	WaitingId string `json:"waiting_id"`
	// when its list was written, unix milliseconds, 0 for not known
	UpdatedMillis int64 `json:"updated_millis"`
	// its answer is held for this view alone
	AskedLive bool `json:"asked_live"`
	// it offers more than is listed
	Truncated      bool  `json:"truncated"`
	PublicCount    int64 `json:"public_count"`
	PortCount      int64 `json:"port_count"`
	SubnetCount    int64 `json:"subnet_count"`
	LanDeviceCount int64 `json:"lan_device_count"`
	// it is known to offer nothing now
	OffersNothing bool `json:"offers_nothing"`

	// what is on it, the most used first, as many as a row shows, and how many
	// more there are
	Holds          *SidecarBridgeHoldList `json:"holds"`
	HoldsMoreCount int                    `json:"holds_more_count"`
	// the Go apps that run on it, in the same way: a line of their own
	GoApps          *StringList `json:"go_apps"`
	GoAppsMoreCount int         `json:"go_apps_more_count"`
	// a SidecarBridgeEnclave* value, "" for no enclave of this person's
	EnclaveStateId string `json:"enclave_state_id"`
	// the enclave's privacy tier, "" for none, and whether that is off
	TierId  string `json:"tier_id"`
	TierOff bool   `json:"tier_off"`
	// a SidecarBridgePublishName* value (OpenPublishNameViewController)
	PublishNameId string `json:"publish_name_id"`
}

func (self *SidecarBridgeDeviceRow) rowKey() string {
	return self.Key
}

func (self *SidecarBridgeDeviceRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarBridgeDeviceRowList struct {
	exportedList[*SidecarBridgeDeviceRow]
}

// One endpoint: a public name, a port, a forward, a subnet or a device of a local
// network. Its names and description are its device's own words.
type SidecarBridgeEntryRow struct {
	Key        string `json:"key"`
	Version    int64  `json:"version"`
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// a SidecarBridgeSection* value
	SectionId string `json:"section_id"`
	// socket, map, forward, tls, ssh or sock, or a SidecarBridgeKind* value
	KindId  string `json:"kind_id"`
	ProtoId string `json:"proto_id"`
	// 0 for none
	Port        int64  `json:"port"`
	Address     string `json:"address"`
	PrivateName string `json:"private_name"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// label for the person's own words, else what was read of the service
	DescribedById string `json:"described_by_id"`
	// where a forward, a map or a public name leads
	Destination string `json:"destination"`
	UntilMillis int64  `json:"until_millis"`
	AudienceId  string `json:"audience_id"`
	Shared      bool   `json:"shared"`
	Shadowed    bool   `json:"shadowed"`
	// its address may be another's
	AddressUncertain bool `json:"address_uncertain"`
	// reachable, blocked, shared_port, not_from_here, no_address, offline or
	// listed
	BadgeId string `json:"badge_id"`
	// what admits it, or for a blocked one what would
	Rule string `json:"rule"`
	// the person may ask for access to it
	CanAskAccess bool `json:"can_ask_access"`
	CanCopy      bool `json:"can_copy"`
	CanOpen      bool `json:"can_open"`
	// it has a sign-in of its own (BR5)
	CanSignIn bool `json:"can_sign_in"`
	// it is a port that can get a public name
	CanPublishName bool `json:"can_publish_name"`
}

func (self *SidecarBridgeEntryRow) rowKey() string {
	return self.Key
}

func (self *SidecarBridgeEntryRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarBridgeEntryRowList struct {
	exportedList[*SidecarBridgeEntryRow]
}

// A filter of the page by endpoint, with how many it shows of all.
type SidecarBridgeFilter struct {
	// SidecarBridgeFilterBlocked, or a SidecarBridgeSection* value
	Id    string `json:"id"`
	Count int64  `json:"count"`
}

type SidecarBridgeFilterList struct {
	exportedList[*SidecarBridgeFilter]
}

// Whether the page follows the network, and what that asks of the person first.
type SidecarBridgeLive struct {
	// a SidecarBridgeLive* value
	StateId string `json:"state_id"`
	// the whole text, once read. The app shows all of it
	Disclosure *SidecarDisclosureText `json:"disclosure"`
	// the person has this text open, so it can be acknowledged
	CanAcknowledge bool `json:"can_acknowledge"`
	Working        bool `json:"working"`
	// the last act was refused, or its outcome is not known
	Failed bool `json:"failed"`
}

// One port of this device, with everything it is listed as.
type SidecarBridgeLocalPort struct {
	// names it in an action
	Key     string `json:"key"`
	ProtoId string `json:"proto_id"`
	Port    int64  `json:"port"`
	Hidden  bool   `json:"hidden"`
	// the person's own label, "" for none
	Label string `json:"label"`
	// what it says without one
	Description string `json:"description"`
}

type SidecarBridgeLocalPortList struct {
	exportedList[*SidecarBridgeLocalPort]
}

// What this device tells the others of itself.
type SidecarBridgeLocal struct {
	DeviceId string `json:"device_id"`
	// all of it is hidden
	Hidden bool `json:"hidden"`
	// it tells nothing until the person has seen Ports and confirmed them on it
	Unconfirmed bool                        `json:"unconfirmed"`
	Ports       *SidecarBridgeLocalPortList `json:"ports"`
}

// A change of this device.
type SidecarBridgeLocalChange struct {
	Id int64 `json:"id"`
	// a SidecarBridgeAct* value
	ActId string `json:"act_id"`
	// the port, "" for the device
	PortKey string `json:"port_key"`
	// it hides, rather than shows
	Hide bool `json:"hide"`
	// a SidecarBridgeStep* value
	StateId string `json:"state_id"`
}

// An endpoint being copied or opened.
type SidecarBridgeUse struct {
	Id    int64  `json:"id"`
	Key   string `json:"key"`
	ActId string `json:"act_id"`
	// a SidecarBridgeStep* value
	StateId string `json:"state_id"`
	// once done: the address to copy, which is marked sensitive, or the link
	Text string `json:"text"`
}

// The page as it is now.
type SidecarBridgeSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	NetworkName string `json:"network_name"`
	// the network's own block of addresses, "" for not known
	Block string `json:"block"`
	// this device holds its own island's lists alone
	OwnListsOnly      bool               `json:"own_lists_only"`
	SubnetsIncomplete bool               `json:"subnets_incomplete"`
	Live              *SidecarBridgeLive `json:"live"`

	// of all, before the search
	DeviceCount   int64 `json:"device_count"`
	EndpointCount int64 `json:"endpoint_count"`
	BlockedCount  int64 `json:"blocked_count"`
	// SidecarSizeSmall and on, for the form of the two lists
	DevicesSizeId   string `json:"devices_size_id"`
	EndpointsSizeId string `json:"endpoints_size_id"`
	// the search of the list that is open
	Query string `json:"query"`
	// the search of the devices, for an app that shows them beside the endpoints
	DevicesQuery string `json:"devices_query"`

	Devices *SidecarListWindow `json:"devices"`
	// the rows Devices' edits add
	DeviceRows *SidecarBridgeDeviceRowList `json:"device_rows"`

	// the endpoints shown: a device's, or everyone's
	EndpointsOpen     bool                       `json:"endpoints_open"`
	EndpointsDeviceId string                     `json:"endpoints_device_id"`
	FilterId          string                     `json:"filter_id"`
	Filters           *SidecarBridgeFilterList   `json:"filters"`
	EndpointsEmpty    bool                       `json:"endpoints_empty"`
	Endpoints         *SidecarListWindow         `json:"endpoints"`
	EndpointRows      *SidecarBridgeEntryRowList `json:"endpoint_rows"`

	// the device whose endpoints are shown, and what may be changed of it when
	// it is this one
	Device *SidecarBridgeDeviceRow `json:"device"`
	Local  *SidecarBridgeLocal     `json:"local"`
	// its harnesses, and the enclave that it is, null for none
	Harnesses *SidecarBridgeHarnessList `json:"harnesses"`
	Enclave   *SidecarBridgeEnclave     `json:"enclave"`

	// null where this device can make none
	NewEnclave *SidecarBridgeNewEnclave `json:"new_enclave"`

	// the endpoint whose page is open. Null once it is not listed any more
	Entry *SidecarBridgeEntryRow `json:"entry"`
	// of an endpoint that is blocked, what would open it
	Rule *SidecarBridgeRule `json:"rule"`
	// asking for access to it, where the person may not add the rule. Null for none,
	// as always on ur.io's page, whose browser has no connection to open
	Access *SidecarBridgeAccess `json:"access"`

	Use    *SidecarBridgeUse         `json:"use"`
	Change *SidecarBridgeLocalChange `json:"change"`
}

// The Bridge controller's source. Its calls wait on the core or the daemon.
type sidecarBridgeSource interface {
	// SidecarListeners.List's answer, with this device's own view.
	list(ctx context.Context) ([]byte, error)
	// The network's name and its block, "" for not known. From memory.
	network() (name string, block string)
	// This device's sidecar id, "" for none. From memory.
	deviceId() string

	// Whether following the lists tells the others what this device has. A page
	// tells nothing, so there is nothing to acknowledge before it follows them.
	tellsOthers() bool
	// The disclosure's text now, and whether it is the person's to acknowledge.
	disclosure(ctx context.Context) (text *SidecarDisclosureText, person bool, err error)
	listenDisclosure(changed func()) Sub
	// The person has all of text open. Refused for one that is not the text now.
	openDisclosure(ctx context.Context, text *SidecarDisclosureText) error
	// The same of its acknowledgment.
	acknowledgeDisclosure(ctx context.Context, text *SidecarDisclosureText) error

	// Tells of each change of the lists, and of the disclosure being asked for,
	// until the answer closes.
	follow(changed func(), asked func()) (Sub, error)
	// Asks each device for its list now. The answers are told as changes.
	askDevices(ctx context.Context) error

	// SidecarListeners.PlanRule's answer for an endpoint of a device, and
	// AddRule's for a plan. A plan is refused once the policy moved.
	planRule(ctx context.Context, deviceId string, kind string, proto string, port int64) ([]byte, error)
	addRule(ctx context.Context, planId string) ([]byte, error)

	// Whether the person can ask for access here: not in a browser, which has no
	// connection of its own to open. From memory.
	asksAccess() bool
	// SidecarListeners.PlanAccess's answer for an endpoint of a device, and those of
	// AskAccess and CancelAccess, the person's own acts.
	planAccess(ctx context.Context, deviceId string, kind string, proto string, port int64, forMillis int64) ([]byte, error)
	askAccess(ctx context.Context, ask *sidecar.ListenersAccessAsk) ([]byte, error)
	cancelAccess(ctx context.Context, entry sidecar.ListenersRuleEntry) ([]byte, error)

	hideDevice(ctx context.Context, hide bool) error
	hidePort(ctx context.Context, proto string, port int64, hide bool) error
	labelPort(ctx context.Context, proto string, port int64, text string, serviceType string) error
	confirmDevice(ctx context.Context) error

	sidecarBridgeHoldsSource
}

// A port of this device in the state. Two are the same when they are equal.
type sidecarBridgeLocalPort struct {
	key    string
	proto  string
	port   int64
	hidden bool
	label  string
	desc   string
	// what it is listed as, by kind and name
	kinds string
}

type sidecarBridgeLocal struct {
	deviceId    string
	hidden      bool
	unconfirmed bool
	ports       []sidecarBridgeLocalPort
}

func (self *sidecarBridgeLocal) port(key string) *sidecarBridgeLocalPort {
	for i := range self.ports {
		if self.ports[i].key == key {
			return &self.ports[i]
		}
	}
	return nil
}

// What this device, of the id deviceId, tells the others of itself, nil where
// that cannot be changed now. A label or a hiding is of a port, with every
// service on it.
func (self *sidecarBridgeAnswer) local(deviceId string) *sidecarBridgeLocal {
	device := self.device(deviceId)
	if device == nil || device.Whose != sidecarBridgeThisDevice || device.Suspended {
		return nil
	}
	local := &sidecarBridgeLocal{deviceId: deviceId}
	if device.Withheld != nil {
		switch *device.Withheld {
		case sidecarBridgeBadgeHidden:
			local.hidden = true
			return local
		case "device":
			local.unconfirmed = true
		default:
			return nil
		}
	}
	mixed := map[string]bool{}
	for i := range device.Entries {
		entry := &device.Entries[i]
		switch entry.Kind {
		case "socket", "map", "forward", "ssh":
		default:
			continue
		}
		listed := entry.published() && entry.Badge == sidecarBridgeBadgeListed
		hidden := entry.Hidden && entry.Badge == sidecarBridgeBadgeHidden
		if entry.Port < 1 || 65535 < entry.Port || entry.Proto != "tcp" && entry.Proto != "udp" || !listed && !hidden {
			continue
		}
		key := entry.Proto + "/" + strconv.FormatInt(entry.Port, 10)
		port := local.port(key)
		if port == nil {
			local.ports = append(local.ports, sidecarBridgeLocalPort{key: key, proto: entry.Proto, port: entry.Port, hidden: hidden})
			port = &local.ports[len(local.ports)-1]
		}
		if port.hidden != hidden {
			// some of it is told and some not: neither act says what it would do
			mixed[key] = true
		}
		if entry.DescBy == "label" {
			port.label = entry.Desc
		} else if port.desc == "" {
			port.desc = entry.Desc
		}
		port.kinds += entry.Kind + "/" + entry.Name + " "
	}
	local.ports = slices.DeleteFunc(local.ports, func(port sidecarBridgeLocalPort) bool { return mixed[port.key] })
	slices.SortFunc(local.ports, func(a sidecarBridgeLocalPort, b sidecarBridgeLocalPort) int {
		return cmp.Or(cmp.Compare(a.port, b.port), strings.Compare(a.proto, b.proto))
	})
	return local
}

// A change of this device in the state. Immutable.
type sidecarBridgeChange struct {
	id   int64
	act  string
	hide bool
	// the port as it was shown, zero for the device
	port sidecarBridgeLocalPort
	// for the first list, every port that was shown
	ports       []sidecarBridgeLocalPort
	text        string
	serviceType string
	step        string
}

type sidecarBridgeUse struct {
	id    int64
	key   string
	act   string
	step  string
	text  string
	entry sidecarBridgeEntry
}

type sidecarBridgeLive struct {
	read sidecarRead
	text *SidecarDisclosureText
	// it is the person's to acknowledge
	person bool
	// the person has text open, whole
	opened    bool
	following bool
	working   bool
	failed    bool
}

type sidecarBridgeState struct {
	read        sidecarRead
	networkName string
	block       string
	// the lists as they were answered, and with what is on the devices
	base     *sidecarBridgeAnswer
	answer   *sidecarBridgeAnswer
	holdings *sidecarBridgeHoldings
	live     sidecarBridgeLive

	// as the person typed them, one for each list
	devicesQuery   string
	endpointsQuery string

	devicesRead   sidecarRead
	devices       sidecarWindow[SidecarBridgeDeviceRow]
	endpointsOpen bool
	scope         sidecarBridgeScope
	endpointsRead sidecarRead
	endpoints     sidecarWindow[SidecarBridgeEntryRow]

	entryDeviceId string
	entryKey      string
	rule          sidecarBridgeRuleState
	access        sidecarBridgeAccessState
	use           *sidecarBridgeUse
	change        *sidecarBridgeChange

	// whether this device can make an enclave
	makesEnclaves bool
	making        sidecarBridgeMake
	end           sidecarBridgeEnd
	// the switches for provider keys, by the enclave's id. Never changed in place
	keys map[string]sidecarBridgeKeys
	// by the enclave's id, of those whose page was open. Never changed in place
	internets map[string]sidecarBridgeInternet
}

// What the two lists read their pages from, which is set on the view's goroutine
// and read off it.
type sidecarBridgePages struct {
	stateLock sync.Mutex
	answer    *sidecarBridgeAnswer
	// the devices' places before answer, for a row whose device has gone
	placeBefore map[string]int
	query       string
	scope       sidecarBridgeScope
	// of answer and scope, made once
	matches *sidecarBridgeMatches
}

func (self *sidecarBridgePages) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *sidecarBridgePages) place(deviceId string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.placeWithLock(deviceId)
}

func (self *sidecarBridgePages) placeWithLock(deviceId string) int {
	if self.answer == nil {
		return 0
	}
	if place, ok := self.answer.placeOf[deviceId]; ok {
		return place
	}
	if place, ok := self.placeBefore[deviceId]; ok {
		return place
	}
	return len(self.answer.Devices)
}

// The devices a query takes, by their places, and the answer they are of.
func (self *sidecarBridgePages) devices() (*sidecarBridgeAnswer, []int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	places := []int{}
	if self.answer != nil {
		for i, device := range self.answer.Devices {
			if self.query == "" || sidecarBridgeFound(self.query, device.Name, device.PrivateName, device.Address) {
				places = append(places, i)
			}
		}
	}
	return self.answer, places
}

func (self *sidecarBridgePages) endpoints() *sidecarBridgeMatches {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.answer == nil {
		return &sidecarBridgeMatches{answer: &sidecarBridgeAnswer{}}
	}
	if self.matches == nil || self.matches.answer != self.answer || self.matches.scope != self.scope {
		self.matches = self.answer.matches(self.scope)
	}
	return self.matches
}

// The two lists' pages. What is shown first is the newest, as the windowed list
// has it, so each compares the other way around.
type sidecarBridgeDevicePages struct{ *sidecarBridgePages }

func (self sidecarBridgeDevicePages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarBridgeDeviceRow]) (*sidecarPage[SidecarBridgeDeviceRow], error) {
	answer, places := self.devices()
	return sidecarPageAt(len(places), request, func(i int, from *SidecarBridgeDeviceRow) int {
		return places[i] - self.place(from.Key)
	}, func(i int) *SidecarBridgeDeviceRow {
		return answer.Devices[places[i]].row()
	}), nil
}

type sidecarBridgeEndpointPages struct{ *sidecarBridgePages }

func (self sidecarBridgeEndpointPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarBridgeEntryRow]) (*sidecarPage[SidecarBridgeEntryRow], error) {
	matches := self.endpoints()
	return sidecarPageAt(len(matches.places), request, func(i int, from *SidecarBridgeEntryRow) int {
		_, entry := matches.at(i)
		return sidecarBridgeCompare(entry, int(matches.places[i].device), from.placed(), self.place(from.DeviceId))
	}, func(i int) *SidecarBridgeEntryRow {
		device, entry := matches.at(i)
		return entry.row(device)
	}), nil
}

// What of a row its place comes from.
func (self *SidecarBridgeEntryRow) placed() *sidecarBridgeEntry {
	return &sidecarBridgeEntry{section: self.SectionId, Port: self.Port, key: self.Key}
}

// The subscriptions of following the network, which are made off the view's
// goroutine and end with the screen, whenever that is.
type sidecarBridgeFollow struct {
	stateLock sync.Mutex
	closed    bool
	sub       Sub
}

func (self *sidecarBridgeFollow) hold(sub Sub) {
	held := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.closed {
			self.sub = sub
		}
		return !self.closed
	}()
	if !held {
		sub.Close()
	}
}

func (self *sidecarBridgeFollow) Close() {
	sub := func() Sub {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		sub := self.sub
		self.sub = nil
		return sub
	}()
	if sub != nil {
		sub.Close()
	}
}

func (self *sidecarBridgeFollow) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.closed
}

// The controller. Safe for concurrent use.
type SidecarBridgeViewController struct {
	*sidecarView[sidecarBridgeState]
	source   sidecarBridgeSource
	settings *sidecarBridgeSettings
	pages    *sidecarBridgePages

	// the goroutine's own
	devices   *sidecarList[sidecarBridgeState, SidecarBridgeDeviceRow]
	endpoints *sidecarList[sidecarBridgeState, SidecarBridgeEntryRow]

	reads sidecarViewAsks
	// read once more after the read that is out
	readNext   bool
	readAt     time.Time
	answeredAt time.Time

	disclosureAsks sidecarViewAsks
	followAsks     sidecarViewAsks
	liveAsks       sidecarViewAsks
	follow         *sidecarBridgeFollow
	queryAsks      sidecarViewAsks
	useAsks        sidecarViewAsks
	ruleAsks       sidecarViewAsks
	accessAsks     sidecarViewAsks
	accessWaits    sidecarViewAsks
	accessSends    sidecarViewSends
	sends          sidecarViewSends
	nextId         int64

	// what is on the devices that state.answer has
	joined    *sidecarBridgeHoldings
	harnesses sidecarBridgePart
	attached  sidecarBridgePart
	goApps    sidecarBridgePart
	cards     sidecarBridgePart
	cardWaits sidecarViewAsks
	makesAsks sidecarViewAsks
	offerAsks sidecarViewAsks
	tierWaits sidecarViewAsks
	madeWaits sidecarViewAsks
	// each by itself: a confirmation can stand for minutes, and what takes it back
	// can't wait for it
	makeSends sidecarViewSends
	takeBacks sidecarViewSends
	ends      sidecarViewSends
	keysPart  sidecarBridgeKeysPart

	// the enclave that is asked for its internet access, and the one of which a choice
	// is looked at, "" for none
	internetId    string
	checkedId     string
	internetAsks  sidecarViewAsks
	internetPlans sidecarViewAsks
	// by the enclave's id
	internetSends map[string]*sidecarViewSends
}

// The endpoints of the network of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenBridgeViewController(api *Api) *SidecarBridgeViewController {
	controller := newSidecarBridgeViewController(self.ctx, newSidecarBridgeViewSource(self, api), newSidecarViewMember(self, api), defaultSidecarBridgeSettings())
	core, remote := self.viewBackends()
	controller.publishesHere(remote != nil || sidecarNamesOwnPorts(self, core))
	return controller
}

// Has the page say whether this device can give its ports public names, by an ur
// or on a Mac by the app itself. Before Start.
func (self *SidecarBridgeViewController) publishesHere(publishes bool) {
	self.change(func(state *sidecarBridgeState) {
		holdings := *state.holdings
		holdings.publishesHere = publishes
		state.holdings = &holdings
	})
}

func newSidecarBridgeViewController(ctx context.Context, source sidecarBridgeSource, member sidecarViewMember, settings *sidecarBridgeSettings) *SidecarBridgeViewController {
	self := &SidecarBridgeViewController{source: source, settings: settings, pages: &sidecarBridgePages{}, internetSends: map[string]*sidecarViewSends{}}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarBridgeState{holdings: &sidecarBridgeHoldings{}}, sidecarViewHooks[sidecarBridgeState]{
		member: member,
		left: func(state *sidecarBridgeState) {
			left := &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
			state.read.fail(left, time.Time{})
			state.live.read.fail(left, time.Time{})
		},
		start: self.start,
		stop: func() {
			self.follow = nil
			self.readNext = false
			self.change(func(state *sidecarBridgeState) {
				state.live.following = false
				state.live.opened = false
			})
		},
		// an address is not kept once it was used, or the screen is gone
		forget: func(state *sidecarBridgeState) {
			state.use = nil
		},
	})
	self.devices = newSidecarList(self.sidecarView, sidecarListConfig[sidecarBridgeState, SidecarBridgeDeviceRow]{
		source:   sidecarBridgeDevicePages{self.pages},
		settings: settings.List,
		windowOf: func(state *sidecarBridgeState) *sidecarWindow[SidecarBridgeDeviceRow] { return &state.devices },
		readOf:   func(state *sidecarBridgeState) *sidecarRead { return &state.devicesRead },
		compare: func(a *SidecarBridgeDeviceRow, b *SidecarBridgeDeviceRow) int {
			return self.pages.place(b.Key) - self.pages.place(a.Key)
		},
		newestFirst: true,
	})
	self.endpoints = newSidecarList(self.sidecarView, sidecarListConfig[sidecarBridgeState, SidecarBridgeEntryRow]{
		source:   sidecarBridgeEndpointPages{self.pages},
		settings: settings.List,
		windowOf: func(state *sidecarBridgeState) *sidecarWindow[SidecarBridgeEntryRow] { return &state.endpoints },
		readOf:   func(state *sidecarBridgeState) *sidecarRead { return &state.endpointsRead },
		compare: func(a *SidecarBridgeEntryRow, b *SidecarBridgeEntryRow) int {
			return sidecarBridgeCompare(b.placed(), self.pages.place(b.DeviceId), a.placed(), self.pages.place(a.DeviceId))
		},
		newestFirst: true,
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarBridgeViewController) AddListener(listener SidecarBridgeViewListener) Sub {
	return self.listen(listener.BridgeChanged)
}

func (self *SidecarBridgeViewController) start() {
	self.keep(self.source.listenDisclosure(func() {
		self.do(self.readDisclosure)
	}))
	self.readDisclosure()
	self.readList(false)
	self.startHolds()
}

// Reads the lists, asked or because they changed. While one read is out, any
// number of changes are one more read after it.
func (self *SidecarBridgeViewController) readList(asked bool) {
	self.change(func(state *sidecarBridgeState) {
		state.read.begin(asked)
	})
	if self.reads.asking() {
		self.readNext = true
		return
	}
	wait := time.Duration(0)
	if !asked && !self.readAt.IsZero() {
		wait = max(self.settings.ReadInterval-time.Since(self.readAt), 0)
	}
	held := self.current().base
	sidecarViewAskShown(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecarBridgeAnswer, error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		return self.readAnswer(ctx, held)
	}, func(answer *sidecarBridgeAnswer, err error) {
		self.readAt = time.Now()
		self.take(answer, err)
		if self.readNext {
			self.readNext = false
			self.readList(false)
		}
	})
}

func (self *SidecarBridgeViewController) readAnswer(ctx context.Context, held *sidecarBridgeAnswer) (*sidecarBridgeAnswer, error) {
	listJson, err := self.source.list(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarBridgeAnswerOf(listJson, held)
}

// Shows an answer, or why there is none.
func (self *SidecarBridgeViewController) take(answer *sidecarBridgeAnswer, err error) {
	if err != nil {
		hidden := false
		self.change(func(state *sidecarBridgeState) {
			if hidden = state.read.fail(err, self.answeredAt); hidden {
				state.base, state.answer = nil, nil
				state.devices = sidecarWindow[SidecarBridgeDeviceRow]{}
				state.endpoints = sidecarWindow[SidecarBridgeEntryRow]{}
			}
		})
		if hidden {
			self.pages.set(func() { self.pages.answer, self.pages.matches = nil, nil })
			self.forgetState()
		}
		return
	}
	self.answeredAt = time.Now()
	name, block := self.source.network()
	another := self.current().base != answer
	self.change(func(state *sidecarBridgeState) {
		sidecarReadAnswered(state, func(state *sidecarBridgeState) *sidecarRead { return &state.read }, self.answeredAt, func() bool {
			state.networkName, state.block = name, block
			return len(answer.Devices) == 0
		})
	})
	self.join(answer)
	if another {
		// an enclave that was let in has a device now
		self.asking(true, self.readCards)
	}
}

// Shows the lists as they were answered, with what is on the devices.
func (self *SidecarBridgeViewController) join(base *sidecarBridgeAnswer) {
	state := self.current()
	last := state.answer
	answer := last
	if base != state.base || self.joined != state.holdings {
		answer = base.with(state.holdings)
		self.joined = state.holdings
	}
	scope := state.scope
	if device := answer.device(scope.deviceId); device != nil {
		// a device that is found to be an enclave of the person's goes by its key
		scope.deviceId = device.key
	}
	self.pages.set(func() {
		if self.pages.answer != nil && self.pages.answer != answer {
			self.pages.placeBefore = self.pages.answer.placeOf
		}
		self.pages.answer = answer
		if state.endpointsOpen {
			self.pages.scope = scope
		}
	})
	self.change(func(state *sidecarBridgeState) {
		state.base, state.answer, state.scope = base, answer, scope
		if state.endpointsOpen && scope.deviceId != "" && answer.device(scope.deviceId) == nil {
			// the device whose page is open has gone
			state.closeEndpoints()
		}
		if _, entry := answer.entry(state.entryDeviceId, state.entryKey); entry == nil {
			state.closeEntry()
		}
	})
	self.planRule(false)
	self.followKeys()
	self.followInternet()
	if last != answer {
		self.devices.open()
		if self.current().endpointsOpen {
			self.endpoints.refresh(false)
		}
	}
}

// Reads the disclosure, and follows the network, or stops, as it says.
func (self *SidecarBridgeViewController) readDisclosure() {
	if !self.source.tellsOthers() {
		if self.follow == nil {
			self.startFollowing()
		}
		return
	}
	type read struct {
		text   *SidecarDisclosureText
		person bool
	}
	self.change(func(state *sidecarBridgeState) {
		state.live.read.begin(false)
	})
	sidecarViewAskShown(self.sidecarView, &self.disclosureAsks, func(ctx context.Context) (*read, error) {
		text, person, err := self.source.disclosure(ctx)
		return &read{text: text, person: person}, err
	}, func(answer *read, err error) {
		self.change(func(state *sidecarBridgeState) {
			live := &state.live
			if err != nil {
				live.read.fail(err, time.Time{})
				return
			}
			live.person = answer.person
			text := *answer.text
			next := text.following(live.text)
			if !next.sameText(live.text) {
				live.opened = false
			}
			live.text = next
			sidecarReadAnswered(state, func(state *sidecarBridgeState) *sidecarRead { return &state.live.read }, time.Now(), func() bool { return false })
		})
		covered := err == nil && self.current().live.covered()
		switch {
		case covered && self.follow == nil:
			self.startFollowing()
		case !covered && self.follow != nil:
			// nothing is followed that is not known to be acknowledged
			self.stopFollowing()
		}
	})
}

// Whether the text now is acknowledged, or asks for nothing. An earlier text's
// acknowledgment that still counts for a while is not enough here.
func (self *sidecarBridgeLive) covered() bool {
	return self.text != nil && self.text.Covered && (!self.text.Asks || self.text.Acknowledged)
}

func (self *SidecarBridgeViewController) stopFollowing() {
	self.followAsks.drop()
	self.liveAsks.drop()
	if self.follow != nil {
		self.follow.Close()
		self.follow = nil
	}
	self.change(func(state *sidecarBridgeState) {
		state.live.following = false
	})
}

func (self *SidecarBridgeViewController) startFollowing() {
	follow := &sidecarBridgeFollow{}
	self.follow = follow
	self.keep(newSub(follow.Close))
	// a list that changes many times is one word that it did
	var told atomic.Bool
	sidecarViewAsk(self.sidecarView, &self.followAsks, func(ctx context.Context) (bool, error) {
		sub, err := self.source.follow(func() {
			if follow.current() && told.CompareAndSwap(false, true) {
				self.do(func() {
					told.Store(false)
					if self.follow == follow {
						self.readList(false)
					}
				})
			}
		}, func() {
			self.do(self.readDisclosure)
		})
		if err != nil {
			return false, err
		}
		follow.hold(sub)
		return true, nil
	}, func(_ bool, err error) {
		if self.follow != follow {
			return
		}
		if err != nil {
			self.stopFollowing()
			self.change(func(state *sidecarBridgeState) {
				state.live.read.fail(err, time.Time{})
			})
			return
		}
		self.change(func(state *sidecarBridgeState) {
			state.live.following = true
		})
		self.askDevices(false)
	})
}

// Asks the devices live, then reads the lists: a device that does not answer
// keeps the list it had.
func (self *SidecarBridgeViewController) askDevices(asked bool) {
	if asked {
		self.change(func(state *sidecarBridgeState) {
			state.read.begin(true)
		})
	}
	sidecarViewAsk(self.sidecarView, &self.liveAsks, func(ctx context.Context) (bool, error) {
		return true, self.source.askDevices(ctx)
	}, func(_ bool, err error) {
		self.readList(asked)
	})
}

// Reads it all again, as the person asked.
func (self *SidecarBridgeViewController) Refresh() {
	self.do(func() {
		self.readDisclosure()
		self.readHolds()
		if self.current().live.following {
			self.askDevices(true)
		} else {
			self.readList(true)
		}
	})
}

// The person has the whole text of the disclosure open, at the version it was
// shown with.
func (self *SidecarBridgeViewController) OpenDisclosure(version int64) {
	self.do(func() {
		live := &self.current().live
		if live.text == nil || live.text.Version != version || live.opened || live.working {
			return
		}
		self.actOnDisclosure(live.text, self.source.openDisclosure, func(state *sidecarBridgeState) {
			state.live.opened = true
		})
	})
}

// Acknowledges the disclosure that the person has open, and follows the network
// from then on.
func (self *SidecarBridgeViewController) AcknowledgeDisclosure(version int64) {
	self.do(func() {
		if live := &self.current().live; live.canAcknowledge() && live.text.Version == version {
			self.actOnDisclosure(live.text, self.source.acknowledgeDisclosure, nil)
		}
	})
}

func (self *sidecarBridgeLive) canAcknowledge() bool {
	return self.text != nil && self.text.Asks && !self.covered() && self.person && self.opened && !self.working
}

func (self *SidecarBridgeViewController) actOnDisclosure(text *SidecarDisclosureText, act func(ctx context.Context, text *SidecarDisclosureText) error, done func(state *sidecarBridgeState)) {
	self.change(func(state *sidecarBridgeState) {
		state.live.working, state.live.failed = true, false
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, act(ctx, text)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarBridgeState) {
			state.live.working, state.live.failed = false, err != nil
			if err == nil && done != nil && text.sameText(state.live.text) {
				done(state)
			}
		})
		self.readDisclosure()
	})
}

// Loads the next devices, as the app nears the end.
func (self *SidecarBridgeViewController) LoadMoreDevices() {
	self.do(self.devices.loadOlder)
}

// Loads the devices before those shown, as the app nears the beginning.
func (self *SidecarBridgeViewController) LoadEarlierDevices() {
	self.do(self.devices.loadNewer)
}

func (self *SidecarBridgeViewController) LoadMoreEndpoints() {
	self.do(self.endpoints.loadOlder)
}

func (self *SidecarBridgeViewController) LoadEarlierEndpoints() {
	self.do(self.endpoints.loadNewer)
}

// Whether each list is at its beginning, as the app's scrolling says.
func (self *SidecarBridgeViewController) SetAtStart(devices bool, endpoints bool) {
	self.do(func() {
		self.devices.setAtNewest(devices)
		self.endpoints.setAtNewest(endpoints)
	})
}

// The search of the list that is open.
func (self *sidecarBridgeState) query() string {
	if self.endpointsOpen {
		return self.endpointsQuery
	}
	return self.devicesQuery
}

// Searches the devices, or the endpoints where they are open.
func (self *SidecarBridgeViewController) SetQuery(query string) {
	self.do(func() {
		self.setQuery(query, self.current().endpointsOpen)
	})
}

// Searches the devices, whether or not the endpoints are open.
func (self *SidecarBridgeViewController) SetDevicesQuery(query string) {
	self.do(func() {
		self.setQuery(query, false)
	})
}

func (self *SidecarBridgeViewController) setQuery(query string, endpoints bool) {
	if runes := []rune(query); self.settings.QueryRuneCount < len(runes) {
		query = string(runes[:self.settings.QueryRuneCount])
	}
	typed := func(state *sidecarBridgeState) *string {
		if endpoints {
			return &state.endpointsQuery
		}
		return &state.devicesQuery
	}
	if query == *typed(self.current()) {
		return
	}
	self.change(func(state *sidecarBridgeState) {
		*typed(state) = query
	})
	sidecarViewAsk(self.sidecarView, &self.queryAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.QueryWait)
	}, func(_ bool, err error) {
		self.search()
	})
}

func sidecarBridgeQuery(typed string) string {
	return strings.ToLower(strings.TrimSpace(typed))
}

// Applies what was typed to the lists.
func (self *SidecarBridgeViewController) search() {
	state := self.current()
	query := sidecarBridgeQuery(state.devicesQuery)
	changed := false
	self.pages.set(func() {
		changed = self.pages.query != query
		self.pages.query = query
	})
	if changed && state.answer != nil {
		self.devices.openNewest()
	}
	if scope := state.scope; state.endpointsOpen && scope.query != sidecarBridgeQuery(state.endpointsQuery) {
		scope.query = sidecarBridgeQuery(state.endpointsQuery)
		self.show(scope)
	}
}

// Shows the endpoints of scope from the first one.
func (self *SidecarBridgeViewController) show(scope sidecarBridgeScope) {
	another := scope.deviceId != self.current().scope.deviceId || !self.current().endpointsOpen
	self.pages.set(func() {
		self.pages.scope = scope
	})
	self.change(func(state *sidecarBridgeState) {
		state.endpointsOpen, state.scope = true, scope
		if another {
			// another device's rows are not this one's
			state.endpoints = sidecarWindow[SidecarBridgeEntryRow]{}
			state.endpointsRead = sidecarRead{}
			state.closeEntry()
		}
	})
	self.endpoints.openNewest()
	self.followKeys()
	self.followInternet()
}

// Shows a device's endpoints, by the key of its row or its sidecar id. Nothing for a
// device that is not listed.
func (self *SidecarBridgeViewController) OpenDevice(deviceId string) {
	deviceId = idTextOf(deviceId)
	self.do(func() {
		answer := self.current().answer
		if answer == nil {
			return
		}
		if device := answer.device(deviceId); device != nil {
			self.change(func(state *sidecarBridgeState) {
				state.endpointsQuery = ""
			})
			self.show(sidecarBridgeScope{deviceId: device.key})
		}
	})
}

// Shows everyone's endpoints, with a filter or "" for all.
func (self *SidecarBridgeViewController) OpenEndpoints(filterId string) {
	self.do(func() {
		if filterId == "" || filterId == SidecarBridgeFilterBlocked || slices.Contains(sidecarBridgeSections, filterId) {
			if self.current().scope.deviceId != "" {
				self.change(func(state *sidecarBridgeState) {
					state.endpointsQuery = ""
				})
			}
			self.show(sidecarBridgeScope{filter: filterId, query: sidecarBridgeQuery(self.current().endpointsQuery)})
		}
	})
}

func (self *sidecarBridgeState) closeEndpoints() {
	self.endpointsOpen, self.scope, self.endpointsQuery = false, sidecarBridgeScope{}, ""
	self.endpoints = sidecarWindow[SidecarBridgeEntryRow]{}
	self.closeEntry()
}

// Leaves the endpoints for the devices.
func (self *SidecarBridgeViewController) CloseEndpoints() {
	self.do(func() {
		self.endpoints.asks.drop()
		self.change((*sidecarBridgeState).closeEndpoints)
		self.followKeys()
		self.followInternet()
	})
}

// Opens the page of an endpoint that is shown.
func (self *SidecarBridgeViewController) OpenEntry(key string) {
	self.do(func() {
		if row := self.endpoints.row(key); row != nil {
			self.change(func(state *sidecarBridgeState) {
				if state.entryKey != row.Key {
					state.rule, state.access = sidecarBridgeRuleState{}, sidecarBridgeAccessState{}
				}
				state.entryDeviceId, state.entryKey = row.DeviceId, row.Key
			})
			self.planRule(false)
		}
	})
}

func (self *SidecarBridgeViewController) CloseEntry() {
	self.do(func() {
		self.change((*sidecarBridgeState).closeEntry)
	})
}

func (self *sidecarBridgeState) closeEntry() {
	self.entryDeviceId, self.entryKey = "", ""
	self.rule, self.access = sidecarBridgeRuleState{}, sidecarBridgeAccessState{}
}

// Copies or opens the endpoint of key, which the person was shown at the version
// of its row. The app copies or opens the text once the use is done, and closes
// it.
func (self *SidecarBridgeViewController) UseEntry(key string, version int64, actId string) {
	self.do(func() {
		state := self.current()
		row := self.endpoints.row(key)
		if row == nil || row.Version != version || state.answer == nil {
			return
		}
		device, entry := state.answer.entry(row.DeviceId, key)
		if entry == nil || sidecarBridgeUseText(actId, device, entry) == "" {
			return
		}
		self.nextId += 1
		use := &sidecarBridgeUse{id: self.nextId, key: key, act: actId, step: SidecarBridgeStepWorking, entry: *entry}
		self.change(func(state *sidecarBridgeState) {
			state.use = use
		})
		deviceId := device.Sidecar
		held := state.base
		sidecarViewAsk(self.sidecarView, &self.useAsks, func(ctx context.Context) (*sidecarBridgeAnswer, error) {
			return self.readAnswer(ctx, held)
		}, func(answer *sidecarBridgeAnswer, err error) {
			next := *use
			next.step = SidecarBridgeStepFailed
			if err == nil {
				next.step = SidecarBridgeStepChanged
				if device, entry := answer.entry(deviceId, key); entry != nil && *entry == use.entry {
					if text := sidecarBridgeUseText(actId, device, entry); text != "" {
						next.step, next.text = SidecarBridgeStepDone, text
					}
				}
				self.take(answer, nil)
			}
			self.change(func(state *sidecarBridgeState) {
				if state.use == use {
					state.use = &next
				}
			})
		})
	})
}

// What an act does with an endpoint, "" for one it cannot be done with.
func sidecarBridgeUseText(act string, device *sidecarBridgeDevice, entry *sidecarBridgeEntry) string {
	switch act {
	case SidecarBridgeUseCopy:
		return entry.copyText()
	case SidecarBridgeUseOpen:
		return entry.openText(device)
	}
	return ""
}

func (self *SidecarBridgeViewController) CloseUse(id int64) {
	self.do(func() {
		self.change(func(state *sidecarBridgeState) {
			if state.use != nil && state.use.id == id {
				state.use = nil
			}
		})
	})
}

// What may be changed of this device now, nil for nothing.
func (self *SidecarBridgeViewController) local(answer *sidecarBridgeAnswer) *sidecarBridgeLocal {
	deviceId := self.source.deviceId()
	if answer == nil || deviceId == "" {
		return nil
	}
	return answer.local(deviceId)
}

// Hides this device from the others, or, once confirmed, shows it again.
func (self *SidecarBridgeViewController) SetDeviceHidden(hide bool) {
	self.do(func() {
		if local := self.local(self.current().answer); local != nil && local.hidden != hide {
			self.begin(&sidecarBridgeChange{act: SidecarBridgeActHideDevice, hide: hide})
		}
	})
}

// Lets this computer tell its list, once the person has confirmed the ports that
// are shown.
func (self *SidecarBridgeViewController) ConfirmDevice() {
	self.do(func() {
		if local := self.local(self.current().answer); local != nil && local.unconfirmed {
			self.begin(&sidecarBridgeChange{act: SidecarBridgeActConfirmDevice, ports: local.ports})
		}
	})
}

// Hides one port from the others with every service on it, or, once confirmed,
// shows it again.
func (self *SidecarBridgeViewController) SetPortHidden(portKey string, hide bool) {
	self.do(func() {
		if local := self.local(self.current().answer); local != nil && !local.hidden {
			if port := local.port(portKey); port != nil && port.hidden != hide {
				self.begin(&sidecarBridgeChange{act: SidecarBridgeActHidePort, hide: hide, port: *port})
			}
		}
	})
}

// Gives one port a label, "" to take it away, and a service type: a type's name,
// "none" for none, or "" for the port's own. The type a port has now is not told
// by the core, so an app says that saving sets it.
func (self *SidecarBridgeViewController) SetPortLabel(portKey string, text string, serviceType string) {
	self.do(func() {
		text := sidecarViewLine(text)
		serviceType := strings.TrimSpace(serviceType)
		if serviceType != "" && text == "" || strings.ContainsAny(serviceType, " \t\r\n") {
			return
		}
		if local := self.local(self.current().answer); local != nil && !local.hidden {
			if port := local.port(portKey); port != nil && !port.hidden {
				self.begin(&sidecarBridgeChange{act: SidecarBridgeActLabel, port: *port, text: text, serviceType: serviceType})
			}
		}
	})
}

// Makes a change at once, or asks first about one that tells others more.
func (self *SidecarBridgeViewController) begin(change *sidecarBridgeChange) {
	if running := self.current().change; running != nil && running.step == SidecarBridgeStepWorking {
		return
	}
	self.nextId += 1
	change.id, change.step = self.nextId, SidecarBridgeStepConfirm
	self.setChange(change)
	if change.act == SidecarBridgeActLabel || change.hide {
		self.send(change)
	}
}

func (self *SidecarBridgeViewController) setChange(change *sidecarBridgeChange) {
	self.change(func(state *sidecarBridgeState) {
		state.change = change
	})
}

// Makes the change that was asked about.
func (self *SidecarBridgeViewController) ConfirmChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step == SidecarBridgeStepConfirm {
			self.send(change)
		}
	})
}

// Closes a change that is not being made.
func (self *SidecarBridgeViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step != SidecarBridgeStepWorking {
			self.setChange(nil)
		}
	})
}

// Makes a change, once, if this device is still as it was shown.
func (self *SidecarBridgeViewController) send(change *sidecarBridgeChange) {
	working := *change
	working.step = SidecarBridgeStepWorking
	self.setChange(&working)
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
		answer, err := self.readAnswer(ctx, nil)
		if err != nil {
			return SidecarBridgeStepFailed, err
		}
		local := self.local(answer)
		if local == nil {
			return SidecarBridgeStepChanged, nil
		}
		switch working.act {
		case SidecarBridgeActHideDevice:
			if local.hidden == working.hide {
				return SidecarBridgeStepDone, nil
			}
			return SidecarBridgeStepDone, self.source.hideDevice(ctx, working.hide)
		case SidecarBridgeActConfirmDevice:
			if !local.unconfirmed || !slices.Equal(local.ports, working.ports) {
				return SidecarBridgeStepChanged, nil
			}
			return SidecarBridgeStepDone, self.source.confirmDevice(ctx)
		}
		if port := local.port(working.port.key); port == nil || *port != working.port {
			return SidecarBridgeStepChanged, nil
		}
		if working.act == SidecarBridgeActHidePort {
			return SidecarBridgeStepDone, self.source.hidePort(ctx, working.port.proto, working.port.port, working.hide)
		}
		return SidecarBridgeStepDone, self.source.labelPort(ctx, working.port.proto, working.port.port, working.text, working.serviceType)
	}, func(step string, err error) {
		next := working
		next.step = step
		if err != nil {
			next.step = SidecarBridgeStepFailed
		}
		self.setChange(&next)
		self.readList(false)
	})
}

// The snapshot now, whole.
func (self *SidecarBridgeViewController) GetSnapshot() *SidecarBridgeSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows as what changed since the version the app holds.
func (self *SidecarBridgeViewController) GetSnapshotSince(version int64) *SidecarBridgeSnapshot {
	state, nowVersion, held := self.since(version)
	var heldDevices *sidecarWindow[SidecarBridgeDeviceRow]
	var heldEndpoints *sidecarWindow[SidecarBridgeEntryRow]
	if held != nil {
		heldDevices, heldEndpoints = &held.devices, &held.endpoints
	}
	deviceRows := &SidecarBridgeDeviceRowList{}
	endpointRows := &SidecarBridgeEntryRowList{}
	snapshot := &SidecarBridgeSnapshot{
		Version:           nowVersion,
		Read:              state.read.snapshot(),
		NetworkName:       state.networkName,
		Block:             state.block,
		Live:              state.live.snapshot(),
		Query:             state.query(),
		DevicesQuery:      state.devicesQuery,
		Devices:           sidecarListWindowOf(&state.devices, heldDevices, deviceRows.Add),
		DeviceRows:        deviceRows,
		EndpointsOpen:     state.endpointsOpen,
		EndpointsDeviceId: state.scope.deviceId,
		FilterId:          state.scope.filter,
		Filters:           &SidecarBridgeFilterList{},
		EndpointsEmpty:    state.endpointsOpen && state.endpointsRead.answered && state.endpoints.empty(),
		Harnesses:         &SidecarBridgeHarnessList{},
		Endpoints:         sidecarListWindowOf(&state.endpoints, heldEndpoints, endpointRows.Add),
		EndpointRows:      endpointRows,
		DevicesSizeId:     SidecarSizeSmall,
		EndpointsSizeId:   SidecarSizeSmall,
	}
	if state.answer != nil {
		self.addAnswer(snapshot, state)
	}
	if state.makesEnclaves {
		snapshot.NewEnclave = state.making.snapshot()
	}
	if use := state.use; use != nil {
		snapshot.Use = &SidecarBridgeUse{Id: use.id, Key: use.key, ActId: use.act, StateId: use.step, Text: use.text}
	}
	if change := state.change; change != nil {
		snapshot.Change = &SidecarBridgeLocalChange{Id: change.id, ActId: change.act, PortKey: change.port.key, Hide: change.hide, StateId: change.step}
	}
	return snapshot
}

func (self *SidecarBridgeViewController) addAnswer(snapshot *SidecarBridgeSnapshot, state *sidecarBridgeState) {
	answer := state.answer
	snapshot.OwnListsOnly = answer.Lists == "own"
	snapshot.SubnetsIncomplete = answer.SubnetsIncomplete
	snapshot.DeviceCount = int64(len(answer.Devices))
	snapshot.EndpointCount = int64(answer.total)
	snapshot.BlockedCount = int64(answer.counts[SidecarBridgeFilterBlocked])
	snapshot.DevicesSizeId = sidecarSizeOf(len(answer.Devices))
	snapshot.EndpointsSizeId = sidecarSizeOf(answer.total)
	for _, filter := range append([]string{SidecarBridgeFilterBlocked}, sidecarBridgeSections...) {
		if count := answer.counts[filter]; 0 < count {
			snapshot.Filters.Add(&SidecarBridgeFilter{Id: filter, Count: int64(count)})
		}
	}
	if device := answer.device(state.scope.deviceId); device != nil {
		snapshot.Device = device.row()
		snapshot.EndpointsSizeId = sidecarSizeOf(len(device.shown))
		snapshot.Enclave = state.enclaveSnapshot()
		for _, row := range sidecarBridgeHarnessRowsOf(device.harnesses) {
			snapshot.Harnesses.Add(row)
		}
		if device.Whose == sidecarBridgeThisDevice {
			snapshot.Local = self.local(answer).snapshot()
		}
	}
	if device, entry := answer.entry(state.entryDeviceId, state.entryKey); entry != nil {
		snapshot.Entry = entry.row(device)
		snapshot.Rule = state.rule.snapshot()
		snapshot.Access = state.access.snapshot()
	}
}

func (self *sidecarBridgeLocal) snapshot() *SidecarBridgeLocal {
	if self == nil {
		return nil
	}
	local := &SidecarBridgeLocal{DeviceId: self.deviceId, Hidden: self.hidden, Unconfirmed: self.unconfirmed, Ports: &SidecarBridgeLocalPortList{}}
	for i := range self.ports {
		port := &self.ports[i]
		local.Ports.Add(&SidecarBridgeLocalPort{
			Key: port.key, ProtoId: port.proto, Port: port.port, Hidden: port.hidden,
			Label: sidecarViewLine(port.label), Description: sidecarViewLine(port.desc),
		})
	}
	return local
}

func (self *sidecarBridgeLive) snapshot() *SidecarBridgeLive {
	live := &SidecarBridgeLive{Disclosure: self.text, CanAcknowledge: self.canAcknowledge(), Working: self.working, Failed: self.failed}
	switch {
	case self.following:
		live.StateId = SidecarBridgeLiveOn
	case self.read.failed || self.read.hidden != "":
		live.StateId = SidecarBridgeLiveUnknown
	case self.text == nil || self.covered():
		live.StateId = SidecarBridgeLiveLoading
	case self.person:
		live.StateId = SidecarBridgeLiveReview
	default:
		live.StateId = SidecarBridgeLiveNetwork
	}
	return live
}
