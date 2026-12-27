//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_publish_name_own.go -- a public name's own address (DESIGN-UI.md, BR6): a
// host at or under a domain that the network has proved. The computer that gives the
// name does everything there (the core's DESIGN.md, 13.10) but one act, which the
// server takes from the person's own sign-in alone: it adds the host to the network's
// zone, or takes it out. That is done here, by the person's press.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The network's zone, over the person's own sign-in.
type sidecarPublishNameZone interface {
	// Asks once: GET for sidecar.NetworkDnsPath, and a POST of request for the two paths
	// of a custom host. The status and the body are the server's, a refusal's too. After
	// an error of a change it is not known whether it was made.
	ask(ctx context.Context, path string, request any) (int, []byte, error)
	// The network that this device's names are of, nil where it isn't known here.
	networkId() *sidecar.Id
}

// What one of those requests came to: a SidecarPublishNameError* value, and for
// SidecarPublishNameErrorFirstDays until when.
type sidecarPublishNameActError struct {
	id          string
	untilMillis int64
}

func (self *sidecarPublishNameActError) Error() string {
	return "the network's zone: " + self.id
}

// What an act on a name that failed says.
func sidecarPublishNameActErrorOf(err error) sidecarPublishNameActError {
	var refusal *sidecarPublishNameActError
	switch {
	case err == nil:
		return sidecarPublishNameActError{}
	case errors.As(err, &refusal):
		return *refusal
	}
	// the list says whether it came through
	return sidecarPublishNameActError{id: SidecarPublishNameErrorNotReached}
}

// Why the server did nothing, by its status and body.
func sidecarPublishNameZoneRefusal(status int, body []byte) *sidecarPublishNameActError {
	httpError := &connect.HttpStatusError{StatusCode: status, Body: body}
	switch {
	case status == http.StatusUnauthorized, sidecarTeamAsksSignIn(httpError):
		return &sidecarPublishNameActError{id: SidecarPublishNameErrorSignIn}
	case RolePermissionRefused(httpError):
		return &sidecarPublishNameActError{id: SidecarPublishNameErrorRole}
	case status == http.StatusConflict:
		return &sidecarPublishNameActError{id: SidecarPublishNameErrorMapped}
	case status == http.StatusPaymentRequired, status == http.StatusTooManyRequests:
		refusal := sidecar.ParseDnsApiError(status, body, 0).Refusal
		switch {
		case refusal == nil:
		case refusal.LimitKey == sidecar.AclTlsEndpointsLimitKey && 0 < refusal.UntilMs:
			return &sidecarPublishNameActError{id: SidecarPublishNameErrorFirstDays, untilMillis: refusal.UntilMs}
		case refusal.LimitKey == sidecar.AclTlsEndpointsLimitKey:
			return &sidecarPublishNameActError{id: SidecarPublishNameErrorRestricted}
		case refusal.LimitKey == sidecarPublishNameEntriesKey:
			return &sidecarPublishNameActError{id: SidecarPublishNameErrorEntries}
		}
	case http.StatusBadRequest <= status && status < http.StatusInternalServerError:
		return &sidecarPublishNameActError{id: SidecarPublishNameErrorRefused}
	}
	return &sidecarPublishNameActError{id: SidecarPublishNameErrorNotReached}
}

// The key of the plan's DNS entries in a refusal.
const sidecarPublishNameEntriesKey = "dns_entries"

// One request on the zone, and its answer read into answer.
func sidecarPublishNameAskZone(ctx context.Context, zone sidecarPublishNameZone, path string, request any, answer any) error {
	if zone == nil {
		return &sidecarPublishNameActError{id: SidecarPublishNameErrorNotReached}
	}
	status, body, err := zone.ask(ctx, path, request)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return err
	case status != http.StatusOK:
		return sidecarPublishNameZoneRefusal(status, body)
	}
	return json.Unmarshal(body, answer)
}

// What the network's zone says of its own domains and hosts.
type sidecarPublishNameZoneAnswer struct {
	NetworkId     sidecar.Id                `json:"network_id"`
	CustomDomains []sidecar.DnsCustomDomain `json:"custom_domains"`
	CustomHosts   []sidecar.DnsCustomHost   `json:"custom_hosts"`
}

func readSidecarPublishNameZone(ctx context.Context, zone sidecarPublishNameZone) (*sidecarPublishNameZoneAnswer, error) {
	answer := &sidecarPublishNameZoneAnswer{}
	if err := sidecarPublishNameAskZone(ctx, zone, sidecar.NetworkDnsPath, nil, answer); err != nil {
		return nil, err
	}
	if networkId := zone.networkId(); networkId != nil && *networkId != answer.NetworkId {
		// the sign-in is of another network than the computer
		return nil, errSidecarPublishNameAnswer
	}
	return answer, nil
}

// The network's proved domains as the sheet offers them. Immutable.
type sidecarPublishNameDomains struct {
	domains []string
	// a SidecarPublishNameDomains* value, "" where there is one
	reasonId string
}

func sidecarPublishNameDomainsOf(answer *sidecarPublishNameZoneAnswer, err error) *sidecarPublishNameDomains {
	if err != nil {
		switch sidecarPublishNameActErrorOf(err).id {
		case SidecarPublishNameErrorRole:
			return &sidecarPublishNameDomains{reasonId: SidecarPublishNameDomainsRole}
		case SidecarPublishNameErrorSignIn:
			return &sidecarPublishNameDomains{reasonId: SidecarPublishNameDomainsSignIn}
		}
		return &sidecarPublishNameDomains{reasonId: SidecarPublishNameDomainsUnread}
	}
	domains := &sidecarPublishNameDomains{}
	for _, row := range answer.CustomDomains {
		if row.Domain != "" && sidecarViewLine(row.Domain) == row.Domain && !slices.Contains(domains.domains, row.Domain) {
			domains.domains = append(domains.domains, row.Domain)
		}
	}
	if len(domains.domains) == 0 {
		domains.reasonId = SidecarPublishNameDomainsNone
	}
	return domains
}

// The own address in the sheet, "" for a name of ours.
func (self *sidecarPublishNameSheet) ownHost() string {
	switch label := self.label(); {
	case self.domain == "":
		return ""
	case label == "":
		return self.domain
	default:
		return label + "." + self.domain
	}
}

// Whether the computer's answer is for the address in the sheet.
func (self *sidecarPublishNameSheet) answered() bool {
	return self.choices != nil && self.choices.OwnHost == self.ownHost()
}

// How the own address can be led here: a CNAME can't stand at the domain itself.
func (self *sidecarPublishNameSheet) recordWayIds() []string {
	switch self.ownHost() {
	case "":
		return nil
	case self.domain:
		return []string{SidecarPublishNameWayAddress}
	}
	return []string{SidecarPublishNameWayAddress, SidecarPublishNameWayAlias}
}

// The one chosen, and the one that lets nobody else in where that isn't offered.
func (self *sidecarPublishNameSheet) recordWay() string {
	recordWayIds := self.recordWayIds()
	switch {
	case len(recordWayIds) == 0:
		return ""
	case slices.Contains(recordWayIds, self.recordWayId):
		return self.recordWayId
	}
	return recordWayIds[0]
}

func sidecarPublishNameModeOf(recordWayId string) string {
	switch recordWayId {
	case SidecarPublishNameWayAddress:
		return sidecar.DnsCustomHostModeStrong
	case SidecarPublishNameWayAlias:
		return sidecar.DnsCustomHostModeWeak
	}
	return ""
}

func sidecarPublishNameWayOf(mode string) string {
	if mode == sidecar.DnsCustomHostModeWeak {
		return SidecarPublishNameWayAlias
	}
	return SidecarPublishNameWayAddress
}

// Fills in what the sheet says of an own address, and whether it can be published
// with that. Host is the own address then, and what the computer called it is ours.
func (self *SidecarPublishNameForm) own(sheet *sidecarPublishNameSheet, domains *sidecarPublishNameDomains) bool {
	if domains != nil {
		self.Domains.addAll(domains.domains...)
		self.DomainsReasonId = domains.reasonId
	}
	if self.Domain = sheet.domain; self.Domain == "" {
		return sheet.answered()
	}
	self.RecordWayIds.addAll(sheet.recordWayIds()...)
	self.RecordWayId = sheet.recordWay()
	self.Host = ""
	if sheet.nameErrorId != SidecarPublishNameErrorInvalid {
		self.Host = sidecarViewLine(sheet.ownHost())
	}
	if !sheet.answered() {
		return false
	}
	if sheet.choices.Name != "" && sheet.choices.HostSuffix != "" {
		self.AlsoHost = sidecarViewLine(sheet.choices.Name + sheet.choices.HostSuffix)
	}
	self.TermsUrl = sidecarPublishNameTermsUrl(sheet.choices.Terms)
	self.TermsVersion = sidecarPublishNameTermsVersion(self.TermsUrl)
	return self.AlsoHost != "" && (sheet.choices.Terms == "" || self.TermsUrl != "")
}

// The address of the certificate authority's terms, "" for one that a person can't be
// shown.
func sidecarPublishNameTermsUrl(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || sidecarViewLine(address) != address {
		return ""
	}
	return address
}

// The file that the terms are, without its ending: Let's Encrypt names each version's
// after its number and its day.
func sidecarPublishNameTermsVersion(termsUrl string) string {
	parsed, err := url.Parse(termsUrl)
	if err != nil {
		return ""
	}
	file := path.Base(parsed.Path)
	version := strings.TrimSuffix(file, path.Ext(file))
	if !strings.ContainsAny(version, "0123456789") || sidecarViewLine(version) != version {
		return ""
	}
	return version
}

var sidecarPublishNameOwnProblems = []string{
	SidecarPublishNameOwnProblemTerms, SidecarPublishNameOwnProblemAccount, SidecarPublishNameOwnProblemAdmin, SidecarPublishNameOwnProblemCaa,
}

// Says of a name with an own address how far that is. open says that the computer
// gives the name now.
func (self *SidecarPublishedName) own(name *sidecar.TlsName, open bool) {
	own := name.Own
	self.Own, self.AlsoHost, self.Host, self.RecordWayId = true, self.Host, sidecarViewLine(own.Host), sidecarPublishNameWayOf(own.Mode)
	if !open {
		return
	}
	self.Url, self.UrlSecret = "", false
	if own.State == sidecar.TlsNameOwnOpen {
		address := own.Url
		if name.Audience == SidecarBridgeAudienceLink {
			address = own.Link
		}
		self.Url = sidecarPublishNameUrl(own.Host, address)
		self.UrlSecret = self.Url != "" && name.Audience == SidecarBridgeAudienceLink
	} else {
		self.StateId, self.CanNewLink = SidecarPublishNameStateOpening, false
	}
	caa := false
	for _, record := range own.Records {
		if record == nil || !slices.Contains([]string{SidecarPublishNameRecordAddress, SidecarPublishNameRecordCaa, SidecarPublishNameRecordCaaDomain}, record.Use) {
			// one of a newer ur's can't be explained
			continue
		}
		caa = caa || record.Found && record.Use != SidecarPublishNameRecordAddress
		self.Records.Add(&SidecarPublishNameRecord{
			UseId: record.Use, Type: sidecarViewLine(record.Type), Name: sidecarViewLine(record.Name), Value: sidecarViewLine(record.Value), Found: record.Found,
		})
	}
	self.CheckedMillis = max(own.CheckedMs, 0)
	switch own.State {
	case sidecar.TlsNameOwnUnallowed, sidecar.TlsNameOwnChecking, sidecar.TlsNameOwnRecords, sidecar.TlsNameOwnCertificate, sidecar.TlsNameOwnOpen, sidecar.TlsNameOwnRefused:
		self.OwnStateId = own.State
	}
	if slices.Contains(sidecarPublishNameOwnProblems, own.Problem) {
		self.OwnProblemId = own.Problem
	}
	self.CanCheck = !self.Working && self.OwnStateId != SidecarPublishNameOwnOpen
	// the press is for what is shown
	self.CanAllow = !self.Working && self.Host == own.Host && self.AlsoHost == name.Host && (self.OwnStateId == SidecarPublishNameOwnUnallowed ||
		self.OwnStateId == SidecarPublishNameOwnRefused && (self.RecordWayId == SidecarPublishNameWayAlias || caa))
}

// What stands before the domain in the own address of a name.
func sidecarPublishNameBefore(own *sidecar.TlsNameOwn) string {
	return strings.TrimSuffix(strings.TrimSuffix(own.Host, own.Domain), ".")
}

// Reads the network's domains for the sheet that is open.
func (self *SidecarPublishNameViewController) readDomains() {
	if self.zone == nil || self.current().sheet == nil {
		return
	}
	if domains := self.current().domains; domains == nil || domains.reasonId != "" {
		self.change(func(state *sidecarPublishNameState) {
			state.domains = &sidecarPublishNameDomains{reasonId: SidecarPublishNameDomainsReading}
		})
	}
	sidecarViewAsk(self.sidecarView, &self.domainAsks, func(ctx context.Context) (*sidecarPublishNameZoneAnswer, error) {
		return readSidecarPublishNameZone(ctx, self.zone)
	}, func(answer *sidecarPublishNameZoneAnswer, err error) {
		domains := sidecarPublishNameDomainsOf(answer, err)
		self.change(func(state *sidecarPublishNameState) { state.domains = domains })
		if sheet := self.current().sheet; sheet != nil && sheet.domain != "" && !slices.Contains(domains.domains, sheet.domain) {
			// an ended name's domain, which the network has no more
			self.setDomain("")
		}
	})
}

// One of Domains for the page's address, or "" for a name of ours. The name's field
// starts anew.
func (self *SidecarPublishNameViewController) SetDomain(domain string) {
	self.do(func() {
		state := self.current()
		if state.sheet == nil || state.sheet.domain == domain || domain != "" && (state.domains == nil || !slices.Contains(state.domains.domains, domain)) {
			return
		}
		self.setDomain(domain)
	})
}

func (self *SidecarPublishNameViewController) setDomain(domain string) {
	if self.edit(func(sheet *sidecarPublishNameSheet) {
		portErrorId := sheet.portErrorId
		sheet.clearErrors()
		sheet.portErrorId, sheet.domain = portErrorId, domain
		// ours is proposed by the computer. For an own one the same word is a start: it
		// is seldom a site that the domain has already
		sheet.name, sheet.nameTyped = sheet.proposal, false
		if domain != "" {
			sheet.name = cmp.Or(sheet.name, "www")
		}
	}) {
		self.check(0)
	}
}

// How an own address is led here, one of RecordWayIds.
func (self *SidecarPublishNameViewController) SetRecordWay(recordWayId string) {
	self.do(func() {
		if sheet := self.current().sheet; sheet == nil || !slices.Contains(sheet.recordWayIds(), recordWayId) {
			return
		}
		self.edit(func(sheet *sidecarPublishNameSheet) {
			sheet.recordWayId = recordWayId
			if sheet.stepId == SidecarPublishNameStepChanged {
				sheet.stepId = ""
			}
		})
	})
}

// Adds the own address of a name to the network's zone, where CanAllow. With
// SidecarPublishNameWayAlias the press accepts what the page says above the button.
func (self *SidecarPublishNameViewController) AllowHost(key string) {
	self.do(func() {
		state := self.current()
		name := state.name(key)
		if name == nil || !state.nameOf(name).CanAllow {
			return
		}
		host := &sidecar.DnsCustomHostAddRequest{Host: name.Own.Host, Owner: sidecar.CanonicalDnsRecordName(name.Host), Mode: name.Own.Mode, WeakDisclosureAccepted: name.Own.Mode == sidecar.DnsCustomHostModeWeak}
		self.actOn(&self.hosts, key, false, func(ctx context.Context, paramsOf func(network string) any) (func(), error) {
			answer := &sidecar.DnsCustomHostAnswer{}
			if err := sidecarPublishNameAskZone(ctx, self.zone, sidecar.NetworkDnsCustomHostAddPath, host, answer); err != nil {
				return nil, err
			}
			if added := answer.CustomHost; answer.Removed || added == nil || added.Host != host.Host || added.Owner != host.Owner || added.CaaMode != host.Mode {
				return nil, errSidecarPublishNameAnswer
			}
			return self.lookAgain(ctx, key, paramsOf)
		})
	})
}

// Looks for the records of a name's own address now, where CanCheck.
func (self *SidecarPublishNameViewController) CheckRecords(key string) {
	self.do(func() {
		state := self.current()
		if name := state.name(key); name == nil || !state.nameOf(name).CanCheck {
			return
		}
		self.actOn(&self.hosts, key, false, func(ctx context.Context, paramsOf func(network string) any) (func(), error) {
			show, err := self.lookAgain(ctx, key, paramsOf)
			if err == nil && show == nil {
				err = errSidecarPublishNameRefused
			}
			return show, err
		})
	})
}

// Has the computer look where a name's own address stands. What shows it is nil where
// the computer couldn't: it looks again by itself.
func (self *SidecarPublishNameViewController) lookAgain(ctx context.Context, key string, paramsOf func(network string) any) (func(), error) {
	answer, err := self.act(ctx, sidecar.TlsMethodNameCheck, paramsOf)
	if err != nil || answer.Problem != "" || answer.Name.Key != key {
		return nil, ctx.Err()
	}
	return func() { self.show(answer.Name) }, nil
}

// Takes the own address of an ended name out of the network's zone, where it is there
// for this name alone.
func (self *SidecarPublishNameViewController) removeHost(ctx context.Context, name *sidecar.TlsName) error {
	if name.Own == nil || name.Own.LeadsElsewhere {
		return nil
	}
	zone, err := readSidecarPublishNameZone(ctx, self.zone)
	if err != nil {
		return err
	}
	owner := sidecar.CanonicalDnsRecordName(name.Host)
	if !slices.ContainsFunc(zone.CustomHosts, func(host sidecar.DnsCustomHost) bool { return host.Host == name.Own.Host && host.Owner == owner }) {
		return nil
	}
	return sidecarPublishNameAskZone(ctx, self.zone, sidecar.NetworkDnsCustomHostRemovePath, &sidecar.DnsCustomHostRemoveRequest{Host: name.Own.Host}, &sidecar.DnsCustomHostAnswer{})
}
