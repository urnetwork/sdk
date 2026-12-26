//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_list.go -- the network's endpoints as Account › Bridge shows
// them (DESIGN-UI.md's BR1 to BR3), from the answer of SidecarListeners.List:
// what each device offers, whether this device reaches it, and what may be
// copied and opened.
//
//   - Names, descriptions and labels are other devices' words. They are shown,
//     and never become a link.
//   - What a device that is suspended or withholds its list holds is not shown,
//     whatever the answer has.
//   - An answer holds each endpoint once. A row is made for the page that is read
//     alone, since a network can have tens of thousands.

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// What a device's list is worth (SidecarBridgeDeviceRow.StatusId). The first that
// holds.
const (
	SidecarBridgeStatusOk        = "ok"
	SidecarBridgeStatusSuspended = "suspended"
	SidecarBridgeStatusOffline   = "offline"
	// something is still to do on the device: see WaitingId
	SidecarBridgeStatusWaiting = "waiting"
	// its list cannot be read
	SidecarBridgeStatusUnavailable = "unavailable"
	// no overlay address is known
	SidecarBridgeStatusNoAddress = "no_address"
	// this device is not in the network now
	SidecarBridgeStatusNotFromHere = "not_from_here"
)

// The kinds of endpoint in the order shown, each a section of a device's page and
// a filter of the page by endpoint.
const (
	SidecarBridgeSectionPublic   = "public"
	SidecarBridgeSectionServices = "services"
	SidecarBridgeSectionForwards = "forwards"
	// subnets and the devices of a local network
	SidecarBridgeSectionRoutes = "routes"
)

// The filter that shows what this device may not reach.
const SidecarBridgeFilterBlocked = "blocked"

// The kinds of a row that are not entries of a list.
const (
	SidecarBridgeKindSubnet    = "subnet"
	SidecarBridgeKindLanDevice = "lan_device"
)

const (
	sidecarBridgeBadgeBlocked   = "blocked"
	sidecarBridgeBadgeReachable = "reachable"
	sidecarBridgeBadgeListed    = "listed"
	sidecarBridgeBadgeHidden    = "hidden"
	sidecarBridgeKindSocket     = "socket"
	sidecarBridgeKindTls        = "tls"
	sidecarBridgeThisDevice     = "this_device"
	sidecarBridgeOwn            = "own"
	sidecarBridgeTagged         = "tagged"
	sidecarBridgeListVersion    = 1
)

// The sections in order, and what each takes.
var sidecarBridgeSections = []string{SidecarBridgeSectionPublic, SidecarBridgeSectionServices, SidecarBridgeSectionForwards, SidecarBridgeSectionRoutes}

func sidecarBridgeSectionOf(kind string) string {
	switch kind {
	case sidecarBridgeKindTls:
		return SidecarBridgeSectionPublic
	case "forward", "map":
		return SidecarBridgeSectionForwards
	case SidecarBridgeKindSubnet, SidecarBridgeKindLanDevice:
		return SidecarBridgeSectionRoutes
	}
	return SidecarBridgeSectionServices
}

// One entry as the answer has it. Two are the same endpoint, unchanged, when they
// are equal.
type sidecarBridgeEntry struct {
	Kind        string `json:"kind"`
	Proto       string `json:"proto"`
	Port        int64  `json:"port"`
	Address     string `json:"address"`
	PrivateName string `json:"private_name"`
	Name        string `json:"name"`
	Desc        string `json:"desc"`
	DescBy      string `json:"desc_by"`
	Target      string `json:"target"`
	To          string `json:"to"`
	Until       string `json:"until"`
	Audience    string `json:"audience"`
	Shared      bool   `json:"shared"`
	Shadowed    bool   `json:"shadowed"`
	V4Uncertain bool   `json:"v4_uncertain"`
	Badge       string `json:"badge"`
	Rule        string `json:"rule"`
	Ask         bool   `json:"ask"`
	Hidden      bool   `json:"hidden"`
	Openable    bool   `json:"openable"`
	OpenUrl     string `json:"open_url"`

	section string
	// its own among its device's for good
	key string
}

// Whether others are told of the entry, so that it is shown as an endpoint.
func (self *sidecarBridgeEntry) published() bool {
	if self.Hidden {
		return false
	}
	switch self.Badge {
	case sidecarBridgeBadgeHidden, "this_device_only", "not_over_overlay", "map_it":
		return false
	}
	return true
}

type sidecarBridgeLanDevice struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// One device of the answer.
type sidecarBridgeDevice struct {
	Sidecar     string                   `json:"sidecar"`
	Name        string                   `json:"name"`
	PrivateName string                   `json:"private_name"`
	Address     string                   `json:"address"`
	Whose       string                   `json:"whose"`
	Online      bool                     `json:"online"`
	AskedLive   bool                     `json:"asked_live"`
	Updated     string                   `json:"updated"`
	Withheld    *string                  `json:"withheld"`
	Badge       string                   `json:"badge"`
	Waiting     string                   `json:"waiting"`
	Truncated   bool                     `json:"truncated"`
	Suspended   bool                     `json:"suspended"`
	Subnets     []string                 `json:"subnets"`
	LanDevices  []sidecarBridgeLanDevice `json:"lan_devices"`
	Entries     []sidecarBridgeEntry     `json:"entries"`

	// what is shown of the entries, subnets and local devices, in the order
	// shown
	shown []sidecarBridgeEntry

	// names it in the app: Sidecar, or for an enclave of this person's its own key.
	// One the network does not list yet has no Sidecar
	key string
	// what is on it, by with
	harnesses []sidecarBridgeHarness
	goApps    []string
	enclave   *sidecarBridgeCard
	// this device, with an ur that can publish
	publishes bool
}

func (self *sidecarBridgeDevice) withheld() string {
	if self.Withheld == nil {
		return ""
	}
	return *self.Withheld
}

// The device's list is not to be read, whatever it holds.
func (self *sidecarBridgeDevice) closed() bool {
	return self.Suspended || self.Withheld != nil
}

// The device's status and, for one that waits, for what.
func (self *sidecarBridgeDevice) status() (statusId string, waitingId string) {
	withheld := self.withheld()
	switch {
	case self.Suspended:
		return SidecarBridgeStatusSuspended, ""
	case self.Badge == "offline":
		return SidecarBridgeStatusOffline, ""
	case self.Badge == "waiting" || self.Waiting != "" || withheld == "disclosure" || withheld == "device" || withheld == "network_ack":
		return SidecarBridgeStatusWaiting, cmp.Or(self.Waiting, withheld)
	case self.Withheld != nil:
		return SidecarBridgeStatusUnavailable, ""
	case self.Badge == "no_address":
		return SidecarBridgeStatusNoAddress, ""
	case self.Badge == "not_from_here":
		return SidecarBridgeStatusNotFromHere, ""
	}
	return SidecarBridgeStatusOk, ""
}

// Whether the device is known to offer nothing now, which is another thing than
// a list that was not read.
func (self *sidecarBridgeDevice) offersNothing() bool {
	if !self.Online || 0 < len(self.shown) || self.Truncated {
		return false
	}
	switch status, _ := self.status(); status {
	case SidecarBridgeStatusOk, SidecarBridgeStatusNoAddress, SidecarBridgeStatusNotFromHere:
		return true
	}
	return false
}

// What List answered. Immutable.
type sidecarBridgeAnswer struct {
	// first, so that two answers are told apart by it alone
	digest [sha256.Size]byte

	V                 int                    `json:"v"`
	Lists             string                 `json:"lists"`
	Devices           []*sidecarBridgeDevice `json:"devices"`
	SubnetsIncomplete bool                   `json:"subnets_incomplete"`

	// each device's place in the answer's order, by its id and by its key
	placeOf map[string]int
	// of what is shown, by section and for SidecarBridgeFilterBlocked
	counts map[string]int
	total  int
}

// Decodes List's answer, or gives held when it says the same.
func sidecarBridgeAnswerOf(listJson []byte, held *sidecarBridgeAnswer) (*sidecarBridgeAnswer, error) {
	digest := sha256.Sum256(listJson)
	if held != nil && held.digest == digest {
		return held, nil
	}
	answer := &sidecarBridgeAnswer{digest: digest, placeOf: map[string]int{}, counts: map[string]int{}}
	if err := json.Unmarshal(listJson, answer); err != nil {
		return nil, err
	}
	if answer.V != sidecarBridgeListVersion {
		return nil, fmt.Errorf("bridge: a list of version %d", answer.V)
	}
	for i, device := range answer.Devices {
		if device == nil || strings.TrimSpace(device.Sidecar) == "" {
			return nil, fmt.Errorf("bridge: a device with no id")
		}
		if _, held := answer.placeOf[device.Sidecar]; held {
			return nil, fmt.Errorf("bridge: a device listed twice")
		}
		answer.placeOf[device.Sidecar] = i
		device.key = device.Sidecar
		device.show()
		answer.total += len(device.shown)
		for j := range device.shown {
			answer.counts[device.shown[j].section] += 1
			if device.shown[j].Badge == sidecarBridgeBadgeBlocked {
				answer.counts[SidecarBridgeFilterBlocked] += 1
			}
		}
	}
	return answer, nil
}

// Sets what is shown of the device.
func (self *sidecarBridgeDevice) show() {
	if self.closed() {
		return
	}
	self.shown = make([]sidecarBridgeEntry, 0, len(self.Entries)+len(self.Subnets)+len(self.LanDevices))
	for i := range self.Entries {
		if self.Entries[i].published() {
			self.shown = append(self.shown, self.Entries[i])
		}
	}
	for _, subnet := range self.Subnets {
		self.shown = append(self.shown, sidecarBridgeEntry{Kind: SidecarBridgeKindSubnet, Address: subnet})
	}
	for _, lanDevice := range self.LanDevices {
		self.shown = append(self.shown, sidecarBridgeEntry{Kind: SidecarBridgeKindLanDevice, Name: lanDevice.Name, Address: lanDevice.Address})
	}
	seen := map[string]int{}
	for i := range self.shown {
		entry := &self.shown[i]
		entry.section = sidecarBridgeSectionOf(entry.Kind)
		// an address is not in the key where a port says which it is, so one that
		// moves is the same endpoint, changed
		place := strconv.FormatInt(entry.Port, 10)
		if entry.section == SidecarBridgeSectionRoutes {
			place = entry.Address
		}
		key := strings.Join([]string{self.Sidecar, entry.Kind, entry.Proto, place, entry.Name}, "/")
		seen[key] += 1
		if 1 < seen[key] {
			key += "/" + strconv.Itoa(seen[key])
		}
		entry.key = key
	}
	slices.SortFunc(self.shown, func(a sidecarBridgeEntry, b sidecarBridgeEntry) int {
		return sidecarBridgeCompare(&a, 0, &b, 0)
	})
}

// The order of two endpoints of the devices at the places a and b: by section,
// then by device, then by port.
func sidecarBridgeCompare(a *sidecarBridgeEntry, aPlace int, b *sidecarBridgeEntry, bPlace int) int {
	return cmp.Or(
		cmp.Compare(slices.Index(sidecarBridgeSections, a.section), slices.Index(sidecarBridgeSections, b.section)),
		cmp.Compare(aPlace, bPlace),
		cmp.Compare(a.Port, b.Port),
		strings.Compare(a.key, b.key),
	)
}

// The device of an id or a key, nil for none.
func (self *sidecarBridgeAnswer) device(id string) *sidecarBridgeDevice {
	if place, ok := self.placeOf[id]; ok {
		return self.Devices[place]
	}
	return nil
}

// The endpoint of a row's key with its device, nil for one that is not shown.
func (self *sidecarBridgeAnswer) entry(deviceId string, key string) (*sidecarBridgeDevice, *sidecarBridgeEntry) {
	if device := self.device(deviceId); device != nil {
		for i := range device.shown {
			if device.shown[i].key == key {
				return device, &device.shown[i]
			}
		}
	}
	return nil, nil
}

// What the page by endpoint, or a device's, shows of an answer.
type sidecarBridgeScope struct {
	// a device's key, "" for every device's
	deviceId string
	// a section, SidecarBridgeFilterBlocked, or "" for all
	filter string
	// in lowercase
	query string
}

func (self *sidecarBridgeScope) takes(device *sidecarBridgeDevice, entry *sidecarBridgeEntry) bool {
	switch self.filter {
	case "", entry.section:
	case SidecarBridgeFilterBlocked:
		if entry.Badge != sidecarBridgeBadgeBlocked {
			return false
		}
	default:
		return false
	}
	return self.query == "" || sidecarBridgeFound(self.query, entry.Name, entry.Desc, entry.Address, entry.PrivateName, strconv.FormatInt(entry.Port, 10), device.Name)
}

// Whether any of texts has query, which is in lowercase.
func sidecarBridgeFound(query string, texts ...string) bool {
	for _, text := range texts {
		if strings.Contains(strings.ToLower(text), query) {
			return true
		}
	}
	return false
}

// Where an endpoint is in an answer.
type sidecarBridgePlace struct {
	device int32
	entry  int32
}

// The endpoints of an answer that a scope takes, in the order shown. Immutable.
type sidecarBridgeMatches struct {
	answer *sidecarBridgeAnswer
	scope  sidecarBridgeScope
	places []sidecarBridgePlace
}

func (self *sidecarBridgeAnswer) matches(scope sidecarBridgeScope) *sidecarBridgeMatches {
	matches := &sidecarBridgeMatches{answer: self, scope: scope}
	// each device's are in order, so a section at a time is in order too
	for _, section := range sidecarBridgeSections {
		for i, device := range self.Devices {
			if scope.deviceId != "" && scope.deviceId != device.key {
				continue
			}
			for j := range device.shown {
				if entry := &device.shown[j]; entry.section == section && scope.takes(device, entry) {
					matches.places = append(matches.places, sidecarBridgePlace{device: int32(i), entry: int32(j)})
				}
			}
		}
	}
	return matches
}

func (self *sidecarBridgeMatches) at(i int) (*sidecarBridgeDevice, *sidecarBridgeEntry) {
	device := self.answer.Devices[self.places[i].device]
	return device, &device.shown[self.places[i].entry]
}

// A device as its row says it.
func (self *sidecarBridgeDevice) row() *SidecarBridgeDeviceRow {
	row := &SidecarBridgeDeviceRow{
		Key:            self.key,
		Name:           sidecarViewLine(self.Name),
		PrivateName:    sidecarViewLine(self.PrivateName),
		Address:        sidecarViewLine(self.Address),
		WhoseId:        self.Whose,
		AskedLive:      self.AskedLive,
		UpdatedMillis:  sidecarBridgeMillis(self.Updated),
		Truncated:      self.Truncated,
		SubnetCount:    int64(len(self.Subnets)),
		LanDeviceCount: int64(len(self.LanDevices)),
		OffersNothing:  self.offersNothing(),
		PublishNameId:  self.publishNameId(),
	}
	self.addHolds(row)
	row.StatusId, row.WaitingId = self.status()
	if self.closed() {
		row.SubnetCount, row.LanDeviceCount = 0, 0
	}
	for i := range self.shown {
		switch self.shown[i].section {
		case SidecarBridgeSectionPublic:
			row.PublicCount += 1
		case SidecarBridgeSectionServices, SidecarBridgeSectionForwards:
			row.PortCount += 1
		}
	}
	return row
}

// An endpoint as its row says it.
func (self *sidecarBridgeEntry) row(device *sidecarBridgeDevice) *SidecarBridgeEntryRow {
	return &SidecarBridgeEntryRow{
		Key:              self.key,
		DeviceId:         device.Sidecar,
		DeviceName:       sidecarViewLine(device.Name),
		SectionId:        self.section,
		KindId:           self.Kind,
		ProtoId:          self.Proto,
		Port:             self.Port,
		Address:          sidecarViewLine(self.Address),
		PrivateName:      sidecarViewLine(self.PrivateName),
		Name:             sidecarViewLine(self.Name),
		Description:      sidecarViewLine(self.Desc),
		DescribedById:    self.DescBy,
		Destination:      sidecarViewLine(cmp.Or(self.To, self.Target)),
		UntilMillis:      sidecarBridgeMillis(self.Until),
		AudienceId:       self.Audience,
		Shared:           self.Shared,
		Shadowed:         self.Shadowed,
		AddressUncertain: self.V4Uncertain,
		BadgeId:          self.Badge,
		Rule:             sidecarViewLine(self.Rule),
		CanAskAccess:     self.Ask && self.Badge == sidecarBridgeBadgeBlocked,
		CanCopy:          self.copyText() != "",
		CanOpen:          self.openText(device) != "",
		CanSignIn:        self.Kind == sidecarBridgeKindTls && strings.TrimSpace(self.Name) != "" && 1 <= self.Port && self.Port <= 65535,
		CanPublishName: self.Kind == sidecarBridgeKindSocket && self.Proto == "tcp" && 1 <= self.Port && self.Port <= 65535 &&
			device.publishNameId() == SidecarBridgePublishNameCan,
	}
}

// A time of the answer, in unix milliseconds, 0 for none.
func sidecarBridgeMillis(text string) int64 {
	if text == "" {
		return 0
	}
	at, err := time.Parse("2006-01-02T15:04Z", text)
	if err != nil {
		return 0
	}
	return max(at.UnixMilli(), 0)
}

// The address to copy, "" for one that is none or has more in it than an
// address.
func (self *sidecarBridgeEntry) copyText() string {
	if self.Address == "" || strings.ContainsFunc(self.Address, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}) {
		return ""
	}
	return self.Address
}

// The link that opens the endpoint, "" where this device is not known to reach
// it. It is the core's, and exactly the endpoint's address with http or https: no
// name, label or path makes a link.
func (self *sidecarBridgeEntry) openText(device *sidecarBridgeDevice) string {
	reached := self.Badge == sidecarBridgeBadgeReachable || device.Whose == sidecarBridgeThisDevice && self.Badge == sidecarBridgeBadgeListed
	if !self.Openable || !reached || self.copyText() == "" || self.OpenUrl != "http://"+self.Address && self.OpenUrl != "https://"+self.Address {
		return ""
	}
	parsed, err := url.Parse(self.OpenUrl)
	if err != nil || parsed.Host != self.Address || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return ""
	}
	return self.OpenUrl
}
