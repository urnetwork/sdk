//go:build !ios_extension

package sdk

// sidecar_team_domains_view_controller.go -- a network's own domains
// (DESIGN-UI.md's TM9 for a Team, and the same page for a person's own network,
// since every plan has them): each with whether the network has proved it and the
// DNS records to keep, and for an Owner adding, checking and removing one. The
// domain's mail is the mail records controller's.
//
//   - Who may read the Team's settings sees every domain. Anyone else in the Team
//     sees the verified ones, which is said (Whole).
//   - The person of a personal network is its Owner, and sees every domain too. A
//     server without that list names the verified ones, with those added since the
//     app started beside them.
//   - Ownership is told by the TXT record alone, and nothing here says that mail
//     works.
//   - Removing is confirmed for one domain, and ends with the Team or the role it
//     was opened with.

import (
	"context"
	"strings"
	"time"
)

// Whether the network has proved a domain (SidecarTeamDomainRow.StateId).
const (
	SidecarTeamDomainVerified = "verified"
	// verified, but the newest checks did not find the TXT record: the domain is
	// dropped at DropMillis unless one does
	SidecarTeamDomainFailing = "failing"
	// added, and not looked up yet
	SidecarTeamDomainWaiting = "waiting"
	// looked up, and the TXT record was not there
	SidecarTeamDomainMissing = "missing"
)

// What a domain's record is for (SidecarTeamDomainRecord.UseId).
const (
	// proves that the network holds the domain
	SidecarTeamRecordOwnership = "ownership"
	// lets the domain's certificates be made
	SidecarTeamRecordCertificate = "certificate"
	// signs the domain's mail
	SidecarTeamRecordMailSigning = "mail_signing"
)

// The server's limits, and what it does with a domain whose record is gone.
type sidecarTeamDomainsSettings struct {
	DomainCount     int64
	DomainByteCount int
	LabelByteCount  int
	// a domain is dropped this long after the first check that failed
	DropWait time.Duration
}

func defaultSidecarTeamDomainsSettings() *sidecarTeamDomainsSettings {
	return &sidecarTeamDomainsSettings{
		DomainCount: 20,
		// a DNS name without its challenge label
		DomainByteCount: 253 - len("_urnetwork-challenge."),
		LabelByteCount:  63,
		DropWait:        7 * 24 * time.Hour,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamDomainsViewListener interface {
	TeamDomainsChanged()
}

// One DNS record to keep. Name and Value are copied as they are.
type SidecarTeamDomainRecord struct {
	// a SidecarTeamRecord* value
	UseId string `json:"use_id"`
	// TXT, CNAME or NS
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SidecarTeamDomainRecordList struct {
	exportedList[*SidecarTeamDomainRecord]
}

// One domain, by its name.
type SidecarTeamDomainRow struct {
	Domain string `json:"domain"`
	// a SidecarTeamDomain* value
	StateId string `json:"state_id"`
	// unix milliseconds, 0 for not known
	VerifyMillis int64 `json:"verify_millis"`
	CheckMillis  int64 `json:"check_millis"`
	DropMillis   int64 `json:"drop_millis"`
	// what is known of the records to keep, ownership first
	Records *SidecarTeamDomainRecordList `json:"records"`
	// the records could not be read now, though the domain is listed
	RecordsUnread bool `json:"records_unread"`
	// how the names that sign the Team's mail are set: SidecarTeamMailNames or
	// SidecarTeamMailZone, "" where the domain has no such choice. Records has the ones
	// of the way chosen, and SetMailWay changes only what is shown here
	MailWayId  string      `json:"mail_way_id"`
	MailWayIds *StringList `json:"mail_way_ids"`
	// the zone is ours at the domain's own name servers, as last looked
	ZoneSet bool `json:"zone_set"`
}

type SidecarTeamDomainRowList struct {
	exportedList[*SidecarTeamDomainRow]
}

// The domain that is being added.
type SidecarTeamDomainForm struct {
	Id int64 `json:"id"`
	// SidecarTeamStepEdit, or a SidecarTeamStep* value
	StateId string `json:"state_id"`
	Domain  string `json:"domain"`
	// "" where it is fine or not typed yet, else a SidecarTeamField* value
	DomainErrorId string `json:"domain_error_id"`
	CanSend       bool   `json:"can_send"`
	SendReasonId  string `json:"send_reason_id"`
	ErrorId       string `json:"error_id"`
	ErrorMessage  string `json:"error_message"`
}

// A check or a removal of one domain (SidecarTeamDomainsSnapshot.Check, Removal).
type SidecarTeamDomainAct struct {
	Id     int64  `json:"id"`
	Domain string `json:"domain"`
	// a SidecarTeamStep* value
	StateId string `json:"state_id"`
	// a check that is done: whether it found the TXT record
	Found        bool   `json:"found"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamDomainsSnapshot struct {
	Version int64                     `json:"version"`
	Read    *SidecarReadState         `json:"read"`
	Domains *SidecarTeamDomainRowList `json:"domains"`
	// every domain is here, not the verified ones alone
	Whole bool `json:"whole"`
	// there are more than these
	HasMore bool `json:"has_more"`
	// the most a Team has
	MaxCount int64 `json:"max_count"`

	// why adding, checking and removing are not offered, "" where they are
	ChangeReasonId string `json:"change_reason_id"`
	// the Team has as many as it can
	Full bool `json:"full"`

	Form    *SidecarTeamDomainForm `json:"form"`
	Check   *SidecarTeamDomainAct  `json:"check"`
	Removal *SidecarTeamDomainAct  `json:"removal"`
}

// A domain in the facts.
type sidecarTeamDomainFact struct {
	domain       string
	verified     bool
	verifyMillis int64
	checkMillis  int64
	failMillis   int64
	records      []SidecarTeamDomainRecord
	// the records of each way to set the names that sign mail (sidecar_team_mail_zone.go).
	// mailZone is empty where the domain has no such choice
	mailNames   []SidecarTeamDomainRecord
	mailZone    []SidecarTeamDomainRecord
	mailZoneSet bool
	// the zone, which has the CNAMEs, was not read
	recordsUnread bool
}

// The domains in the facts.
type sidecarTeamDomainFacts struct {
	known   bool
	whole   bool
	more    bool
	domains []sidecarTeamDomainFact
}

// The Domains controller's source.
type sidecarTeamDomainsSource interface {
	sidecarTeamSource
	addDomain(ctx context.Context, domain string) error
	// Looks the TXT record up. Whether it is there.
	checkDomain(ctx context.Context, domain string) (bool, error)
	removeDomain(ctx context.Context, domain string) error
}

type sidecarTeamDomainForm struct {
	id      int64
	step    string
	domain  string
	touched bool
	target  sidecarTeamTarget
	err     *sidecarTeamError
}

type sidecarTeamDomainAct struct {
	id     int64
	domain string
	step   string
	found  bool
	target sidecarTeamTarget
	err    *sidecarTeamError
}

type sidecarTeamDomainsState struct {
	read    sidecarRead
	facts   *sidecarTeamFacts
	form    *sidecarTeamDomainForm
	check   *sidecarTeamDomainAct
	removal *sidecarTeamDomainAct
	// the way each domain's mail records are shown by, where the person chose one.
	// Replaced and never changed
	mailWays map[string]string
}

// The controller. Safe for concurrent use.
type SidecarTeamDomainsViewController struct {
	*sidecarView[sidecarTeamDomainsState]
	source   sidecarTeamDomainsSource
	settings *sidecarTeamDomainsSettings

	// the goroutine's own
	reading *sidecarTeamReading[sidecarTeamDomainsState]
	sends   sidecarViewSends
	nextId  int64
}

// The domains of the network of the person signed in to api, a Team or their own.
// Close it with the screen.
func (self *Sidecar) OpenTeamDomainsViewController(api *Api) *SidecarTeamDomainsViewController {
	return newSidecarTeamDomainsViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api), defaultSidecarTeamDomainsSettings())
}

func newSidecarTeamDomainsViewController(ctx context.Context, source sidecarTeamDomainsSource, member sidecarViewMember, settings *sidecarTeamDomainsSettings) *SidecarTeamDomainsViewController {
	self := &SidecarTeamDomainsViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamDomainsState{}, sidecarViewHooks[sidecarTeamDomainsState]{
		member: member,
		left: func(state *sidecarTeamDomainsState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() { self.reading.start() },
	})
	self.reading = &sidecarTeamReading[sidecarTeamDomainsState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamDomainsState) *sidecarRead { return &state.read },
		factsOf: func(state *sidecarTeamDomainsState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamDomainsViewController) AddListener(listener SidecarTeamDomainsViewListener) Sub {
	return self.listen(listener.TeamDomainsChanged)
}

// Reads the Team again, as the person asked.
func (self *SidecarTeamDomainsViewController) Refresh() {
	self.do(self.reading.refresh)
}

// What was opened for the domains does not outlive the Team, the role, or the
// domain.
func (self *SidecarTeamDomainsViewController) factsMoved(facts *sidecarTeamFacts) {
	self.change(func(state *sidecarTeamDomainsState) {
		sees := facts.standing.sees(sidecarTeamActManageDomains)
		if form := state.form; form != nil && form.step != SidecarTeamStepSending && (!sees || form.target != facts.target()) {
			state.form = nil
		}
		if removal := state.removal; removal != nil && removal.step == SidecarTeamStepConfirm &&
			(!sees || removal.target != facts.target() || facts.domainFacts.known && facts.domainFacts.of(removal.domain) == nil) {
			state.removal = nil
		}
	})
}

func (self *sidecarTeamDomainFacts) of(domain string) *sidecarTeamDomainFact {
	for i := range self.domains {
		if self.domains[i].domain == domain {
			return &self.domains[i]
		}
	}
	return nil
}

// Why the domains cannot be changed now, "" where they can.
func (self *sidecarTeamDomainsState) notChangeable() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	return self.facts.standing.not(sidecarTeamActManageDomains)
}

// The domain as the server holds it, "" for one that is none: in lowercase with
// no final dot, two labels or more, and the last one not a number.
func (self *sidecarTeamDomainsSettings) domainOf(typed string) string {
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(typed)), ".")
	labels := strings.Split(domain, ".")
	if self.DomainByteCount < len(domain) || len(labels) < 2 {
		return ""
	}
	for _, label := range labels {
		if label == "" || self.LabelByteCount < len(label) || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return ""
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return ""
	}
	return domain
}

// Opens the form that adds a domain.
func (self *SidecarTeamDomainsViewController) OpenAdd() {
	self.do(func() {
		state := self.current()
		if reason := state.notChangeable(); reason != "" && reason != SidecarTeamNotOffline || state.form != nil && state.form.step == SidecarTeamStepSending {
			return
		}
		self.nextId += 1
		form := &sidecarTeamDomainForm{id: self.nextId, step: SidecarTeamStepEdit, target: state.facts.target()}
		self.change(func(state *sidecarTeamDomainsState) {
			state.form = form
		})
	})
}

func (self *SidecarTeamDomainsViewController) edit(id int64, edit func(form *sidecarTeamDomainForm)) {
	self.do(func() {
		self.change(func(state *sidecarTeamDomainsState) {
			if form := state.form; form != nil && form.id == id && (form.step == SidecarTeamStepEdit || form.step == SidecarTeamStepFailed) {
				next := *form
				edit(&next)
				state.form = &next
			}
		})
	})
}

// The domain as it is typed.
func (self *SidecarTeamDomainsViewController) SetDomain(id int64, domain string) {
	self.edit(id, func(form *sidecarTeamDomainForm) {
		form.domain, form.step, form.err = domain, SidecarTeamStepEdit, nil
	})
}

// The person left the field: what is wrong with it is said from now on.
func (self *SidecarTeamDomainsViewController) LeaveDomain(id int64) {
	self.edit(id, func(form *sidecarTeamDomainForm) {
		form.touched = form.domain != ""
	})
}

func (self *SidecarTeamDomainsViewController) CloseAdd(id int64) {
	self.do(func() {
		self.change(func(state *sidecarTeamDomainsState) {
			if state.form != nil && state.form.id == id && state.form.step != SidecarTeamStepSending {
				state.form = nil
			}
		})
	})
}

// Adds the domain that was typed. Adding one that the Team has answers with it
// again, so an answer that was lost can be asked for by the person.
func (self *SidecarTeamDomainsViewController) Add(id int64) {
	self.do(func() {
		state := self.current()
		form := state.form
		if form == nil || form.id != id || form.step != SidecarTeamStepEdit && form.step != SidecarTeamStepFailed ||
			state.notChangeable() != "" || form.target != state.facts.target() || self.settings.domainOf(form.domain) == "" {
			return
		}
		sending := *form
		sending.step, sending.err, sending.domain = SidecarTeamStepSending, nil, self.settings.domainOf(form.domain)
		self.change(func(state *sidecarTeamDomainsState) {
			state.form = &sending
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.addDomain(ctx, sending.domain)
		}, func(_ bool, err error) {
			next := sending
			next.step, next.err = SidecarTeamStepDone, sidecarTeamErrorOf(err)
			if err != nil {
				next.step = SidecarTeamStepFailed
			}
			self.change(func(state *sidecarTeamDomainsState) {
				state.form = &next
			})
			self.source.refresh()
		})
	})
}

// The act on domain when it can be made now, else nil.
func (self *SidecarTeamDomainsViewController) actOn(domain string, running *sidecarTeamDomainAct) *sidecarTeamDomainAct {
	state := self.current()
	if state.notChangeable() != "" || state.facts.domainFacts.of(domain) == nil || running != nil && running.step == SidecarTeamStepSending {
		return nil
	}
	self.nextId += 1
	return &sidecarTeamDomainAct{id: self.nextId, domain: domain, step: SidecarTeamStepConfirm, target: state.facts.target()}
}

// Looks for domain's TXT record now.
func (self *SidecarTeamDomainsViewController) CheckNow(domain string) {
	self.do(func() {
		act := self.actOn(domain, self.current().check)
		if act == nil {
			return
		}
		self.send(act, func(state *sidecarTeamDomainsState) **sidecarTeamDomainAct { return &state.check }, self.source.checkDomain)
	})
}

// Asks whether to remove domain.
func (self *SidecarTeamDomainsViewController) OpenRemoval(domain string) {
	self.do(func() {
		if act := self.actOn(domain, self.current().removal); act != nil {
			self.change(func(state *sidecarTeamDomainsState) {
				state.removal = act
			})
		}
	})
}

func (self *SidecarTeamDomainsViewController) CancelRemoval(id int64) {
	self.do(func() {
		self.change(func(state *sidecarTeamDomainsState) {
			if state.removal != nil && state.removal.id == id && state.removal.step != SidecarTeamStepSending {
				state.removal = nil
			}
		})
	})
}

// Removes the domain, once.
func (self *SidecarTeamDomainsViewController) ConfirmRemoval(id int64) {
	self.do(func() {
		state := self.current()
		removal := state.removal
		if removal == nil || removal.id != id || removal.step != SidecarTeamStepConfirm || state.notChangeable() != "" || removal.target != state.facts.target() {
			return
		}
		self.send(removal, func(state *sidecarTeamDomainsState) **sidecarTeamDomainAct { return &state.removal },
			func(ctx context.Context, domain string) (bool, error) {
				return false, self.source.removeDomain(ctx, domain)
			})
	})
}

// Sends an act, and holds it at its place in the state.
func (self *SidecarTeamDomainsViewController) send(act *sidecarTeamDomainAct, placeOf func(state *sidecarTeamDomainsState) **sidecarTeamDomainAct, write func(ctx context.Context, domain string) (bool, error)) {
	sending := *act
	sending.step = SidecarTeamStepSending
	self.change(func(state *sidecarTeamDomainsState) {
		*placeOf(state) = &sending
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return write(ctx, sending.domain)
	}, func(found bool, err error) {
		next := sending
		next.step, next.found, next.err = SidecarTeamStepDone, found, sidecarTeamErrorOf(err)
		if err != nil {
			next.step = SidecarTeamStepFailed
		}
		self.change(func(state *sidecarTeamDomainsState) {
			*placeOf(state) = &next
		})
		self.source.refresh()
	})
}

// The snapshot now, whole.
func (self *SidecarTeamDomainsViewController) GetSnapshot() *SidecarTeamDomainsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now. A Team has a few domains, so it is whole for any version.
func (self *SidecarTeamDomainsViewController) GetSnapshotSince(version int64) *SidecarTeamDomainsSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarTeamDomainsSnapshot{
		Version:        nowVersion,
		Read:           state.domainsRead(),
		Domains:        &SidecarTeamDomainRowList{},
		MaxCount:       self.settings.DomainCount,
		ChangeReasonId: state.notChangeable(),
		Check:          state.check.snapshot(),
		Removal:        state.removal.snapshot(),
	}
	if state.facts != nil && state.facts.refused == nil {
		facts := &state.facts.domainFacts
		snapshot.Whole, snapshot.HasMore = facts.whole, facts.more
		snapshot.Full = self.settings.DomainCount <= int64(len(facts.domains))
		for i := range facts.domains {
			snapshot.Domains.Add(self.rowOf(&facts.domains[i], state.mailWays[facts.domains[i].domain]))
		}
	}
	if form := state.form; form != nil {
		snapshot.Form = &SidecarTeamDomainForm{Id: form.id, StateId: form.step, Domain: form.domain}
		snapshot.Form.ErrorId, snapshot.Form.ErrorMessage = form.err.snapshot()
		if form.touched && self.settings.domainOf(form.domain) == "" {
			snapshot.Form.DomainErrorId = SidecarTeamFieldInvalid
		}
		if (form.step == SidecarTeamStepEdit || form.step == SidecarTeamStepFailed) && self.settings.domainOf(form.domain) != "" {
			snapshot.Form.SendReasonId = snapshot.ChangeReasonId
			snapshot.Form.CanSend = snapshot.ChangeReasonId == ""
		}
	}
	return snapshot
}

// The state of the domains' own read, within the Team's. Every member sees the
// verified ones, and so does the person of a personal network.
func (self *sidecarTeamDomainsState) domainsRead() *SidecarReadState {
	domains := sidecarTeamDomainFacts{}
	if self.facts != nil {
		domains = self.facts.domainFacts
	}
	part := sidecarTeamViewDns
	if domains.whole {
		part = sidecarTeamViewSettings
	}
	act := sidecarTeamActOwnKeys
	if self.facts != nil && self.facts.standing.personal {
		act = sidecarTeamActManageDomains
		if domains.whole || self.facts.unread[sidecarTeamViewDomains] != nil {
			part = sidecarTeamViewDomains
		}
	}
	return self.facts.partRead(&self.read, act, part, domains.known, len(domains.domains) == 0)
}

func (self *SidecarTeamDomainsViewController) rowOf(fact *sidecarTeamDomainFact, mailWay string) *SidecarTeamDomainRow {
	row := &SidecarTeamDomainRow{
		Domain: fact.domain, VerifyMillis: fact.verifyMillis, CheckMillis: fact.checkMillis,
		Records: &SidecarTeamDomainRecordList{}, RecordsUnread: fact.recordsUnread,
	}
	switch {
	case fact.verified && fact.failMillis == 0:
		row.StateId = SidecarTeamDomainVerified
	case fact.verified:
		row.StateId = SidecarTeamDomainFailing
	case fact.checkMillis == 0:
		row.StateId = SidecarTeamDomainWaiting
	default:
		row.StateId = SidecarTeamDomainMissing
	}
	if fact.failMillis != 0 {
		row.DropMillis = fact.failMillis + self.settings.DropWait.Milliseconds()
	}
	for i := range fact.records {
		record := fact.records[i]
		row.Records.Add(&record)
	}
	fact.showMailWay(row, mailWay)
	return row
}

func (self *sidecarTeamDomainAct) snapshot() *SidecarTeamDomainAct {
	if self == nil {
		return nil
	}
	act := &SidecarTeamDomainAct{Id: self.id, Domain: self.domain, StateId: self.step, Found: self.found}
	act.ErrorId, act.ErrorMessage = self.err.snapshot()
	return act
}
