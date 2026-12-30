//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_desk_data.go -- the mail Burner's screens share, as plain values:
// the book, the unread counts, the status and a message, and what they come to
// on a screen (DESIGN-UI.md B1, B3, B4, B12, B14 and B20). A source
// (sidecar_mail_desk_core.go) makes them from the core's or the daemon's
// answers, so nothing here imports the core and the js builds have it.
//
// What the sources did not say is left out: a count that is not known is nil,
// never 0.

import (
	"cmp"
	"iter"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// The parts of the book that can each be missing (sidecarDeskBook.unavailable).
const (
	sidecarDeskPartBook          = "book"
	sidecarDeskPartPlace         = "place"
	sidecarDeskPartCoverage      = "coverage"
	sidecarDeskPartPeople        = "people"
	sidecarDeskPartAddresses     = "addresses"
	sidecarDeskPartGroups        = "groups"
	sidecarDeskPartCategories    = "categories"
	sidecarDeskPartVault         = "vault"
	sidecarDeskPartInboxSettings = "inbox_settings"
)

// Where the mail is received, as sidecar_mail_place.go names it.
const (
	// this device or the network's own store receives it
	sidecarDeskPlaceStore     = "store"
	sidecarDeskPlacePaired    = "paired"
	sidecarDeskPlaceElsewhere = "elsewhere"
	// mail is not on for the network
	sidecarDeskPlaceOff = "off"
)

// The kinds of address in the book.
const (
	sidecarDeskKindAdmin = "admin"
	sidecarDeskKindId    = "id"
	sidecarDeskKindAgent = "agent"
	sidecarDeskKindGroup = "group"
)

// The states of a category and of one address of it.
const (
	sidecarDeskCategoryLive   = "live"
	sidecarDeskCategoryPaused = "paused"
	sidecarDeskCategoryBurned = "burned"
)

// The address book. Immutable once made, as everything here is.
type sidecarDeskBook struct {
	// nil where the source does not tell it
	place *sidecarDeskPlace
	// a receiver coverage value
	coverage string
	// admin@ of the network, whether or not that inbox was made; "" where the source does not tell it
	adminAddress string
	addresses    []*sidecarDeskAddress
	groups       []*sidecarDeskGroup
	categories   []*sidecarDeskCategory
	// the logins under no category
	entries []*sidecarDeskSite
	// the ones in Trash, the last deleted first
	trash  []*sidecarDeskTrashed
	people []*sidecarDeskPerson
	// each part that could not be read, with the refusal's code
	unavailable map[string]string
	// the source has neither the mail tools and settings nor the blocking of
	// senders
	noTools bool
	// why no login's password, notes or code shows here at all, "" where they do
	// (SidecarMailCategorySnapshot.SecretsBlocked)
	secretsBlocked string
}

// Where the mail is (sidecar_mail_place.go).
type sidecarDeskPlace struct {
	mode               string
	receiver           string
	receiverClientId   string
	receiverOnline     bool
	offlineSinceMillis int64
	offers             []string
}

type sidecarDeskPreference struct {
	displayName  string
	inAllInboxes bool
	notify       bool
}

type sidecarDeskAddress struct {
	address string
	kind    string
	// a receiver takes its mail
	known bool
	mine  bool
	sidecarDeskPreference
}

type sidecarDeskMember struct {
	memberId  string
	me        bool
	addresses []string
}

type sidecarDeskGroup struct {
	address   string
	localPart string
	// the group itself: its address can be another's later
	repoId string
	known  bool
	// this device may change its people and delete it
	manages bool
	members []*sidecarDeskMember
	sidecarDeskPreference
}

type sidecarDeskCategory struct {
	label          string
	domain         string
	currentAddress string
	addresses      []string
	state          string
	replying       bool
	createdMillis  int64
	sites          []*sidecarDeskSite
	// oldest first, the current one last
	history []*sidecarDeskCategoryAddress
}

type sidecarDeskCategoryAddress struct {
	address       string
	label         string
	current       bool
	state         string
	rotatedMillis int64
	endsMillis    int64
}

// A login without its secrets: which it holds, never their values.
type sidecarDeskSite struct {
	entryId       string
	address       string
	title         string
	username      string
	urls          []string
	hasPassword   bool
	hasNotes      bool
	hasCode       bool
	hasPasskey    bool
	createdMillis int64
	updatedMillis int64
	burned        bool
}

// A login in Trash, and when it is deleted for good.
type sidecarDeskTrashed struct {
	entryId    string
	name       string
	address    string
	endsMillis int64
}

type sidecarDeskPerson struct {
	memberId  string
	role      string
	me        bool
	addresses []string
}

// The Inbox folder's unread counts.
type sidecarDeskUnread struct {
	// by address in lower case
	addresses map[string]int
	// by a category's current label
	categories map[string]int
	// of All inboxes
	inboxes int
	// false: each count is at least what it says
	complete bool
}

// Whether a mail indexer stands. Not known is never "none": a person asked to
// set one up could buy a second.
const (
	SidecarMailIndexerLoading  = "loading"
	SidecarMailIndexerUnknown  = "unknown"
	SidecarMailIndexerStanding = "standing"
	SidecarMailIndexerNone     = "none"
)

type sidecarDeskStatus struct {
	enabled bool
	// the network itself says that mail is off, which not enabled alone does not
	off         bool
	storageFull bool
	// this device receives mail, and what it receives is served
	receiving bool
	serving   bool
	// it cannot receive, or serve what it receives
	receiverProblem bool
	// the approval by which a person lets this device receive, "" for none that
	// waits, and that a person said no
	receiverApprovalId string
	receiverRefused    bool
	// when the permission to receive ends, 0 where it has no end, and that mail was
	// turned off on this device
	receiveEndMillis int64
	offHere          bool
	// while the receiver starts, when mail comes in, 0 for not known
	startsAtMillis int64
	// an Owner or Admin turned mail off for the whole network
	turnedOff bool
	// a SidecarMailIndexer* value
	indexer string
	// see SidecarBurnerHomeSnapshot.PolicyLeavesMailOut
	policyLeavesMailOut bool
	// where the trash isn't emptied as promised, nil where it is
	trash *sidecarDeskTrash
}

// Why messages in Trash that are past their 30 days still stand, "" for none, since when, and how many deleted ones
// could not be erased completely.
type sidecarDeskTrash struct {
	left          string
	sinceMillis   int64
	unerasedCount int
}

// One message as a list and its screen hold it.
type sidecarDeskMail struct {
	id     string
	repoId string
	// where it landed, and what that address is
	address     string
	addressKind string
	burnerLabel string
	// the current label of the category it landed in
	categoryLabel   string
	timeMillis      int64
	from            string
	subject         string
	snippet         string
	attachmentCount int
	seen            bool
	flagged         bool
	trash           bool
	archived        bool
	sent            bool
	spam            bool
	// verdict, model, sender_check, filter, "" for none
	spamReason string
	// the model that said so, as a person reads it, and URnetwork was told of it
	spamModel    string
	spamReported bool
	// parts per thousand
	spamScore int
	// spam, not_spam, "" for none
	verdict string
	// validated, opportunistic, member-signed, "" for any other
	tlsLabel string
	code     string
	// the person's rule that used its unsubscribe link, "" for none
	unsubscribedRuleId string
}

// The category of a message, by its current label.
func (self *sidecarDeskMail) category() string {
	if self.categoryLabel != "" {
		return self.categoryLabel
	}
	return self.burnerLabel
}

// The folders of a list, as the core names them. Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailFolderInbox   = "inbox"
	SidecarMailFolderSent    = "sent"
	SidecarMailFolderSpam    = "spam"
	SidecarMailFolderArchive = "archive"
	SidecarMailFolderTrash   = "trash"

	// every message but the trash, which no list shows
	sidecarDeskFolderAll = "all"
)

func sidecarMailFolderKnown(folder string) bool {
	switch folder {
	case SidecarMailFolderInbox, SidecarMailFolderSent, SidecarMailFolderSpam, SidecarMailFolderArchive, SidecarMailFolderTrash:
		return true
	}
	return false
}

// Whether a message belongs in a folder, by the core's rule (mailFolderHolds):
// trash first, then spam, take it from any other. Asked only of a message the
// person just changed, to take it out of a list at once. The next read says what
// is true.
func (self *sidecarDeskMail) inFolder(folder string) bool {
	if self.trash || folder == SidecarMailFolderTrash {
		return self.trash && folder == SidecarMailFolderTrash
	}
	switch folder {
	case SidecarMailFolderInbox:
		return !self.spam && !self.sent && !self.archived
	case SidecarMailFolderSent:
		return self.sent
	case SidecarMailFolderSpam:
		return self.spam
	case SidecarMailFolderArchive:
		return !self.spam && self.archived
	case sidecarDeskFolderAll:
		return true
	}
	return false
}

// What a change sets of a message; nil and "" keep what it holds.
type sidecarDeskFlags struct {
	seen    *bool
	flagged *bool
	trash   *bool
	archive *bool
	// spam, not_spam, or none, which takes one back
	verdict string
}

const (
	sidecarDeskVerdictSpam    = "spam"
	sidecarDeskVerdictNotSpam = "not_spam"
	sidecarDeskVerdictNone    = "none"
)

// Whether the flags can take a message to another folder.
func (self *sidecarDeskFlags) moves() bool {
	return self.trash != nil || self.archive != nil || self.verdict != ""
}

func (self *sidecarDeskFlags) equal(flags *sidecarDeskFlags) bool {
	same := func(a *bool, b *bool) bool {
		return a == nil && b == nil || a != nil && b != nil && *a == *b
	}
	return same(self.seen, flags.seen) && same(self.flagged, flags.flagged) &&
		same(self.trash, flags.trash) && same(self.archive, flags.archive) && self.verdict == flags.verdict
}

// The message as it is once flags are set. A verdict taken back leaves it where
// it is: only the filter knows.
func (self *sidecarDeskMail) applied(flags *sidecarDeskFlags) *sidecarDeskMail {
	mail := *self
	set := func(field *bool, value *bool) {
		if value != nil {
			*field = *value
		}
	}
	set(&mail.seen, flags.seen)
	set(&mail.flagged, flags.flagged)
	set(&mail.trash, flags.trash)
	set(&mail.archived, flags.archive)
	switch flags.verdict {
	case sidecarDeskVerdictSpam:
		mail.verdict = flags.verdict
		mail.spam = true
		mail.spamReason = SidecarMailSpamVerdict
	case sidecarDeskVerdictNotSpam:
		mail.verdict = flags.verdict
		mail.spam = false
		mail.spamReason = ""
	case sidecarDeskVerdictNone:
		mail.verdict = ""
	}
	return &mail
}

// The flags that take a change back: what the message had before.
func (self *sidecarDeskMail) undo(flags *sidecarDeskFlags) *sidecarDeskFlags {
	undo := &sidecarDeskFlags{}
	had := func(value *bool, before bool) *bool {
		if value == nil {
			return nil
		}
		return &before
	}
	undo.seen = had(flags.seen, self.seen)
	undo.flagged = had(flags.flagged, self.flagged)
	undo.trash = had(flags.trash, self.trash)
	undo.archive = had(flags.archive, self.archived)
	if flags.verdict != "" {
		undo.verdict = self.verdict
		if undo.verdict == "" {
			undo.verdict = sidecarDeskVerdictNone
		}
	}
	return undo
}

// A count as a screen shows it, nil where it is not known.
type SidecarMailCount struct {
	Count int `json:"count"`
	// there are more than Count: a plus goes after it
	More bool `json:"more"`
}

// The largest unread count shown.
const sidecarMailCountMax = 999

// A count cut short is at least what it says, and a 0 of one says nothing.
func sidecarMailCountOf(count int, complete bool) *SidecarMailCount {
	switch {
	case sidecarMailCountMax < count:
		return &SidecarMailCount{Count: sidecarMailCountMax, More: true}
	case complete:
		return &SidecarMailCount{Count: count}
	case 0 < count:
		return &SidecarMailCount{Count: count, More: true}
	}
	return nil
}

func (self *sidecarDeskUnread) ofAddress(address string) *SidecarMailCount {
	if self == nil {
		return nil
	}
	return sidecarMailCountOf(self.addresses[strings.ToLower(address)], self.complete)
}

func (self *sidecarDeskUnread) ofCategory(label string) *SidecarMailCount {
	if self == nil {
		return nil
	}
	return sidecarMailCountOf(self.categories[label], self.complete)
}

func (self *sidecarDeskUnread) ofInboxes() *SidecarMailCount {
	if self == nil {
		return nil
	}
	return sidecarMailCountOf(self.inboxes, self.complete)
}

// Whether a part of the book could not be read.
func (self *sidecarDeskBook) misses(part string) bool {
	_, ok := self.unavailable[part]
	return ok
}

// The code of why none of the addresses is known to be the person's, "" where
// they are: whose each is comes from the people.
func (self *sidecarDeskBook) notMine() string {
	for _, part := range []string{sidecarDeskPartBook, sidecarDeskPartAddresses, sidecarDeskPartPeople} {
		if code, ok := self.unavailable[part]; ok {
			return code
		}
	}
	return ""
}

// The network's own domain, "" while it is not known: admin@'s, which sits right
// under it (DESIGN.md §15.8).
func (self *sidecarDeskBook) zone() string {
	if self == nil {
		return ""
	}
	if _, domain, found := strings.Cut(self.adminAddress, "@"); found {
		return domain
	}
	for _, address := range self.addresses {
		if address.kind == sidecarDeskKindAdmin {
			_, domain, _ := strings.Cut(address.address, "@")
			return domain
		}
	}
	return ""
}

// The group at an address, nil for none.
func (self *sidecarDeskBook) group(address string) *sidecarDeskGroup {
	if self == nil {
		return nil
	}
	for _, group := range self.groups {
		if strings.EqualFold(group.address, address) {
			return group
		}
	}
	return nil
}

// The category a label is of, its current one or an earlier one, nil for none.
func (self *sidecarDeskBook) category(label string) *sidecarDeskCategory {
	if self == nil {
		return nil
	}
	for _, category := range self.categories {
		if category.label == label {
			return category
		}
	}
	for _, category := range self.categories {
		if slices.ContainsFunc(category.history, func(address *sidecarDeskCategoryAddress) bool {
			return address.label == label
		}) {
			return category
		}
	}
	return nil
}

// The category an address is of, one it has now or had before, nil for none.
func (self *sidecarDeskBook) categoryOf(address string) *sidecarDeskCategory {
	_, domain, _ := strings.Cut(strings.ToLower(address), "@")
	label, zone, _ := strings.Cut(domain, ".")
	if own := self.zone(); label == "" || own != "" && !strings.EqualFold(zone, own) {
		return nil
	}
	return self.category(label)
}

// What opens logins with no category to open them from, where a category's label
// does (SidecarMailCategoryViewController.ShowCategory): one of them, by its
// entry's id after the first, and all of them. No label is either: each ends in
// four digits after a hyphen (DESIGN.md §15.9).
const (
	sidecarMailLoginKey  = "login:"
	sidecarMailLoginsKey = "logins"
)

func sidecarMailLoginsKeyed(key string) bool {
	return key == sidecarMailLoginsKey || strings.HasPrefix(key, sidecarMailLoginKey)
}

// One of the category's logins, burned where the category is.
func (self *sidecarDeskCategory) loginOf(site *sidecarDeskSite) *sidecarDeskSite {
	if self.state != sidecarDeskCategoryBurned || site.burned {
		return site
	}
	burned := *site
	burned.burned = true
	return &burned
}

// Each login there is, first those under no category. One of a burned category is
// burned.
func (self *sidecarDeskBook) logins() iter.Seq[*sidecarDeskSite] {
	return func(yield func(site *sidecarDeskSite) bool) {
		if self == nil {
			return
		}
		for _, site := range self.entries {
			if !yield(site) {
				return
			}
		}
		for _, category := range self.categories {
			for _, site := range category.sites {
				if !yield(category.loginOf(site)) {
					return
				}
			}
		}
	}
}

// What a login's key opens in a category's place, nil where the login is gone. It
// has no address, so nothing of it is paused, burned, rotated or received.
func (self *sidecarDeskBook) keyedLogins(key string) *sidecarDeskCategory {
	keyed := &sidecarDeskCategory{label: key, state: SidecarMailCategoryLogins}
	if key == sidecarMailLoginsKey {
		keyed.sites = self.entries
		return keyed
	}
	if self.misses(sidecarDeskPartVault) {
		// whether it is gone is not known
		return keyed
	}
	entryId := strings.TrimPrefix(key, sidecarMailLoginKey)
	for _, site := range self.entries {
		if site.entryId == entryId {
			keyed.sites = []*sidecarDeskSite{site}
			return keyed
		}
	}
	for _, category := range self.categories {
		for _, site := range category.sites {
			if site.entryId == entryId {
				keyed.sites = []*sidecarDeskSite{category.loginOf(site)}
				return keyed
			}
		}
	}
	return nil
}

func (self *sidecarDeskBook) preference(address string) *sidecarDeskPreference {
	if self == nil {
		return nil
	}
	for _, own := range self.addresses {
		if strings.EqualFold(own.address, address) {
			return &own.sidecarDeskPreference
		}
	}
	if group := self.group(address); group != nil {
		return &group.sidecarDeskPreference
	}
	return nil
}

// What an inbox is called: the name the person gave it, else "sam@" under the
// network's own domain, else its whole address.
func (self *sidecarDeskBook) inboxName(address string) string {
	if preference := self.preference(address); preference != nil {
		if name := sidecarMailLine(preference.displayName); name != "" && !strings.EqualFold(name, address) {
			return name
		}
	}
	localPart, domain, ok := strings.Cut(address, "@")
	if zone := self.zone(); ok && zone != "" && strings.EqualFold(domain, zone) {
		return localPart + "@"
	}
	return address
}

// Whether All inboxes takes an inbox's mail: it does unless the person said not.
func (self *sidecarDeskBook) inAllInboxes(address string) bool {
	if self.misses(sidecarDeskPartInboxSettings) {
		return true
	}
	preference := self.preference(address)
	return preference == nil || preference.inAllInboxes
}

// What an inbox in a list is. Keep these untyped so gomobile exports them on
// every app platform.
const (
	SidecarMailInboxAll = "all"
	// the person's one address
	SidecarMailInboxMain  = "main"
	SidecarMailInboxOwn   = "own"
	SidecarMailInboxAgent = "agent"
	SidecarMailInboxAdmin = "admin"
	SidecarMailInboxGroup = "group"
)

// One inbox of the person's, in the order the screens list them.
type sidecarDeskInbox struct {
	// a SidecarMailInbox* value
	kind    string
	address string
	known   bool
}

// The person's inboxes: their own, their agents' that hold unread mail, and
// admin@ for an Owner or an Admin, who alone see it in a team (Q-UI-5). Which
// of several is the main one the sources do not say (AN-53): with one, it is
// that one; with more, none is called it.
func (self *sidecarDeskBook) inboxes(unread *sidecarDeskUnread) []*sidecarDeskInbox {
	inboxes := []*sidecarDeskInbox{}
	add := func(kind string, address *sidecarDeskAddress) {
		inboxes = append(inboxes, &sidecarDeskInbox{kind: kind, address: address.address, known: address.known})
	}
	own := 0
	for _, address := range self.addresses {
		if address.mine && address.kind == sidecarDeskKindId {
			own += 1
		}
	}
	for _, address := range self.addresses {
		if address.mine && address.kind == sidecarDeskKindId {
			if own == 1 {
				add(SidecarMailInboxMain, address)
			} else {
				add(SidecarMailInboxOwn, address)
			}
		}
	}
	for _, address := range self.addresses {
		if address.mine && address.kind == sidecarDeskKindAgent {
			if count := unread.ofAddress(address.address); count != nil && 0 < count.Count {
				add(SidecarMailInboxAgent, address)
			}
		}
	}
	administers := slices.ContainsFunc(self.people, func(person *sidecarDeskPerson) bool {
		return person.me && person.administers()
	})
	for _, address := range self.addresses {
		if address.kind == sidecarDeskKindAdmin && (address.mine || administers) {
			add(SidecarMailInboxAdmin, address)
		}
	}
	return inboxes
}

func (self *sidecarDeskPerson) administers() bool {
	return self.role == "owner" || self.role == "admin"
}

// The one person that is this one, nil where the book does not say.
func (self *sidecarDeskBook) me() *sidecarDeskPerson {
	if self == nil || self.misses(sidecarDeskPartPeople) {
		return nil
	}
	var me *sidecarDeskPerson
	for _, person := range self.people {
		if person.me {
			if me != nil {
				return nil
			}
			me = person
		}
	}
	return me
}

// Who can set a mail indexer up where none stands: a SidecarBurnerAsk* value,
// none where the person's role is not known.
func (self *sidecarDeskBook) indexerAsk() string {
	me := self.me()
	if me == nil {
		return SidecarBurnerAskNone
	}
	if me.administers() {
		return SidecarBurnerAskSetUp
	}
	switch me.role {
	case "network_admin", "it_admin", "billing_admin", "auditor", "member":
		return SidecarBurnerAskAdmin
	}
	return SidecarBurnerAskNone
}

// The groups the person is in or manages. Without the people no group is known
// to be the person's, so all show.
func (self *sidecarDeskBook) ownGroups() []*sidecarDeskGroup {
	if self.misses(sidecarDeskPartPeople) {
		return self.groups
	}
	groups := []*sidecarDeskGroup{}
	for _, group := range self.groups {
		if group.manages || group.you() {
			groups = append(groups, group)
		}
	}
	return groups
}

func (self *sidecarDeskGroup) you() bool {
	return slices.ContainsFunc(self.members, func(member *sidecarDeskMember) bool {
		return member.me
	})
}

// A site's name: its title, or the host of its first address on the web.
func (self *sidecarDeskSite) name() string {
	if title := sidecarMailLine(self.title); title != "" {
		return title
	}
	if len(self.urls) == 0 {
		return ""
	}
	host := self.urls[0]
	if _, rest, ok := strings.Cut(host, "://"); ok {
		host = rest
	}
	if end := strings.IndexAny(host, "/?#"); 0 <= end {
		host = host[:end]
	}
	if at := strings.LastIndex(host, "@"); 0 <= at {
		host = host[at+1:]
	}
	host, _, _ = strings.Cut(host, ":")
	return sidecarMailLine(strings.TrimPrefix(host, "www."))
}

// What a search of the logins looks through.
func (self *sidecarDeskSite) words() []string {
	return append(slices.Clone(self.urls), self.title, self.username, self.address)
}

func (self *sidecarDeskSite) matches(query string) bool {
	return sidecarMailMatches(query, self.words()...)
}

// What a category is called: its first site's name, else its label. A login with
// no category is called by its name, else by who signs in, and all of them by "".
func (self *sidecarDeskCategory) name() string {
	if self.state == SidecarMailCategoryLogins {
		if self.label == sidecarMailLoginsKey || len(self.sites) == 0 {
			return ""
		}
		site := self.sites[0]
		return cmp.Or(site.name(), sidecarMailLine(site.username), site.address)
	}
	for _, site := range self.sites {
		if name := site.name(); name != "" && !site.burned {
			return name
		}
	}
	return self.label
}

// A sender's text without the marks that turn the text after them around: a name
// that reads backwards could pass for another. Its lines stay.
func sidecarMailText(text string) string {
	return strings.Map(func(r rune) rune {
		if '\u202a' <= r && r <= '\u202e' || '\u2066' <= r && r <= '\u2069' {
			return -1
		}
		return r
	}, text)
}

// The same on one line.
func sidecarMailLine(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, sidecarMailText(text)))
}

// Who a message says it is from.
type sidecarDeskSender struct {
	// the sender's own claim, "" where it gives none
	name    string
	address string
	initial string
	color   int
}

// The colors behind a sender's initial.
const sidecarMailSenderColorCount = 8

// The sender out of "Dana <dana@sender.example>".
func sidecarDeskSenderOf(from string) sidecarDeskSender {
	line := sidecarMailLine(from)
	sender := sidecarDeskSender{address: line}
	if open := strings.LastIndex(line, "<"); 0 <= open {
		if length := strings.Index(line[open+1:], ">"); 0 <= length {
			sender.name = strings.TrimSpace(line[:open])
			if name := sender.name; 2 <= len(name) && strings.HasPrefix(name, `"`) && strings.HasSuffix(name, `"`) {
				sender.name = strings.TrimSpace(name[1 : len(name)-1])
			}
			sender.address = strings.TrimSpace(line[open+1 : open+1+length])
		}
	}
	shown := sender.name
	if shown == "" {
		shown = sender.address
	}
	for _, r := range shown {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sender.initial = strings.ToUpper(string(r))
			break
		}
	}
	// the hash the first app used, so a sender keeps its color on every device
	hash := int32(0)
	for _, unit := range utf16.Encode([]rune(strings.ToLower(sender.address))) {
		hash = 31*hash + int32(unit)
	}
	sender.color = int((hash%sidecarMailSenderColorCount + sidecarMailSenderColorCount) % sidecarMailSenderColorCount)
	return sender
}

// A code as a person reads it: digits in groups of three or four, anything else
// as it is.
func sidecarMailCodeText(code string) string {
	for _, r := range code {
		if r < '0' || '9' < r {
			return code
		}
	}
	switch length := len(code); length {
	case 6:
		return code[:3] + " " + code[3:]
	case 7, 8:
		return code[:length-4] + " " + code[length-4:]
	}
	return code
}

// Why a message is in Spam (SidecarMailRow.SpamReason). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// the person said so
	SidecarMailSpamVerdict = "verdict"
	// the model they chose did: SpamModelName
	SidecarMailSpamModel = "model"
	// the sender's checks failed
	SidecarMailSpamSenderCheck = "sender_check"
	SidecarMailSpamFilter      = "filter"
	// a reason this app does not know
	SidecarMailSpamOther = "other"
)

// How sure the filter was, in whole percent, -1 where that is not known. Never
// rounded up: 100 is only for certain.
func (self *sidecarDeskMail) spamPercent() int {
	if self.spamReason != SidecarMailSpamFilter || self.spamScore <= 0 {
		return -1
	}
	return min(self.spamScore, 1000) / 10
}
