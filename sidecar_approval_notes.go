//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approval_notes.go -- what an approval page says in words of its own:
// each sentence comes as a note, by its id, the line it is about and its
// values, and the app says it in the person's language (owner decision 1161).
//
// The app's words for an id are localizations' approval_note_<id>. They name
// the note's line, {field}, by the name the page gives that line, and each
// value that is not content by its id: {count}. A value of kind content is what
// the request holds or what came from outside. It stands on a line of its own
// under the sentence, labelled by its id as any line of the page is, never in
// the sentence, where it could pass for the page's words.
//
// A note is never left out. One whose id the app has no words for shows Text,
// the core's English, and so does one without an id, which an older core sent.
// A count is the one number that a language's words bend to: its key has
// plurals, and a note holds one at most.

// What a note says (SidecarApprovalNote.Id).
const (
	// the calendar's server name is not valid: host
	SidecarApprovalNoteCalendarHost = "calendar_host"
	// the line, or what it replaces, holds characters that can't be seen, which
	// are shown as codes
	SidecarApprovalNoteEventHidden       = "event_hidden"
	SidecarApprovalNoteEventHiddenBefore = "event_hidden_before"
	// an address on the line, or on what it replaces, whose domain is not valid:
	// address
	SidecarApprovalNoteEventAddress       = "event_address"
	SidecarApprovalNoteEventAddressBefore = "event_address_before"
	// a link in the event, which a calendar app may make one to tap: url, host
	SidecarApprovalNoteEventLink = "event_link"
	// a link whose host is not valid: url
	SidecarApprovalNoteEventLinkHost = "event_link_host"
	// a link that leads to no host this device can read: url
	SidecarApprovalNoteEventLinkUnknown = "event_link_unknown"
	// this device could not read the message the agent cites
	SidecarApprovalNoteEventSourceUnread = "event_source_unread"
	// the message the agent cites does not hold the event's title, or a link in
	// its location
	SidecarApprovalNoteEventSourceTitle    = "event_source_title"
	SidecarApprovalNoteEventSourceLocation = "event_source_location"
	// some text of the request holds characters that can't be seen, which are
	// shown as codes
	SidecarApprovalNoteRequestHidden = "request_hidden"
	// it counts as high risk
	SidecarApprovalNoteRequestHighRisk = "request_high_risk"
	// what asks had read content from outside
	SidecarApprovalNoteRequestReadOutside = "request_read_outside"
	// a host written in its encoded form, as its name has letters a host's own
	// form does not hold: host
	SidecarApprovalNoteHostInternational = "host_international"
)

// What a note says that may already have been done where a session went on, so
// that approving may do it again (SidecarApprovalDetail.Warnings, before all
// others, and the same of a run's card): device is who did it, time when it began.
// Each has one for this same act and one for another of its kind.
const (
	// its result never arrived
	SidecarApprovalNoteActUnconfirmed        = "act_unconfirmed"
	SidecarApprovalNoteActUnconfirmedSimilar = "act_unconfirmed_similar"
	// it was tried, and it isn't certain that it failed
	SidecarApprovalNoteActUncertain        = "act_uncertain"
	SidecarApprovalNoteActUncertainSimilar = "act_uncertain_similar"
	// it was done, before the session went on here
	SidecarApprovalNoteActDone        = "act_done"
	SidecarApprovalNoteActDoneSimilar = "act_done_similar"
	// device was offline when the session went on without it: there is no time. A
	// run's card then offers "Stop asking in this session"
	// (SidecarThreadSnapshot.StopAskingId; on ur.io SidecarAgentApproval's)
	SidecarApprovalNoteActOffline = "act_offline"
)

// What a note says that approving a request exposes (SidecarApprovalDetail.Warnings).
const (
	// whoever holds the machine could read what the person's devices hold, and
	// from an indexer every member's mail
	SidecarApprovalNoteHolderReads     = "holder_reads"
	SidecarApprovalNoteHolderReadsMail = "holder_reads_mail"
	// who can run commands inside a Cathedral enclave, and read its mail
	SidecarApprovalNoteCathedralCommands  = "cathedral_commands"
	SidecarApprovalNoteCathedralReadsMail = "cathedral_reads_mail"
	// an indexer reads every member's incoming mail
	SidecarApprovalNoteIndexerReadsMail = "indexer_reads_mail"
	// a schedule's runs spend the person's own plan with nobody watching
	SidecarApprovalNoteRunsUnwatched = "runs_unwatched"
	// who will read a message to support
	SidecarApprovalNoteSupportReaders       = "support_readers"
	SidecarApprovalNoteSupportReadersPerson = "support_readers_person"
	SidecarApprovalNoteSupportReadersTriage = "support_readers_triage"
	SidecarApprovalNoteSupportReadersOwn    = "support_readers_own"
	// an import's network, and what it can read
	SidecarApprovalNoteImportOffline    = "import_offline"
	SidecarApprovalNoteImportOnline     = "import_online"
	SidecarApprovalNoteImportReadsAll   = "import_reads_all"
	SidecarApprovalNoteImportReadsRepos = "import_reads_repos"
	// what its model costs (Values has price), or that this device can't read that
	SidecarApprovalNoteImportPrice       = "import_price"
	SidecarApprovalNoteImportPriceUnread = "import_price_unread"
)

// What a note says that keeps Approve away (SidecarApprovalDetail.Reasons).
const (
	// a text or a list is longer than this device shows whole
	SidecarApprovalNoteRequestLong = "request_long"
	// this version of the app does not show all of it
	SidecarApprovalNoteRequestNewer = "request_newer"
	// a sealed part did not open on this device
	SidecarApprovalNoteRequestSealed = "request_sealed"
	// this device could not read all that it holds or names
	SidecarApprovalNoteRequestUnread = "request_unread"
	// what helps where this device takes no yes to an outside repository's use (SidecarApprovalDetail.Instead)
	SidecarApprovalNoteInsteadGitList = "instead_git_list"
	// the same for a change of the file that tells agents what to do, and for a higher budget
	SidecarApprovalNoteInsteadRulesFile = "instead_rules_file"
	SidecarApprovalNoteInsteadBudget    = "instead_budget"
	// what it shows is not what it would do
	SidecarApprovalNoteRequestMismatch = "request_mismatch"
	// this device could not check the name it gives
	SidecarApprovalNoteRequestName = "request_name"
	// a disclosure that comes with it can't be shown here
	SidecarApprovalNoteDisclosureMissing = "disclosure_missing"
	// its link's host is not valid; its link leads to no host this device reads
	SidecarApprovalNoteLinkHost    = "link_host"
	SidecarApprovalNoteLinkUnknown = "link_unknown"
	// a support message's files can't be shown here
	SidecarApprovalNoteSupportFiles = "support_files"
	// a file of it is an image, whose hidden parts go too
	SidecarApprovalNoteSupportImage = "support_image"
	// the calendar link it names can't be read here, is gone, or leads to
	// another calendar now
	SidecarApprovalNoteCalendarLinkUnread  = "calendar_link_unread"
	SidecarApprovalNoteCalendarLinkGone    = "calendar_link_gone"
	SidecarApprovalNoteCalendarLinkChanged = "calendar_link_changed"
)

// What a note says that keeps Approve away on a computer that approves what its own agent asks with its unlock
// (SidecarApprovalDetail.Reasons), and what the network takes in its place (SidecarApprovalDetail.Instead).
const (
	// what it allows lasts, or is more than one act
	SidecarApprovalNoteUnlockLasting = "unlock_lasting"
	// the network's rules take no unlock for it
	SidecarApprovalNoteUnlockPolicy = "unlock_policy"
	// this computer could not read the network's rules for it
	SidecarApprovalNoteUnlockPolicyUnread = "unlock_policy_unread"
	// this computer can't show all of it
	SidecarApprovalNoteUnlockUnshown = "unlock_unshown"
	// another of the person's devices; an approval key on this computer; either
	SidecarApprovalNoteInsteadDevice    = "instead_device"
	SidecarApprovalNoteInsteadKey       = "instead_key"
	SidecarApprovalNoteInsteadDeviceKey = "instead_device_key"
)

// What a note says of a request that the approval key held on this computer approves, not the computer's unlock
// (SidecarApprovalDetail.Meanings, with AsksKey).
const (
	// what it allows lasts, or is more than one act
	SidecarApprovalNoteKeyLasting = "key_lasting"
	// the network's rules take no unlock for it: an admin turned it off, or left it out
	SidecarApprovalNoteKeyPolicy = "key_policy"
	// neither is said
	SidecarApprovalNoteKeyApproves = "key_approves"
)

// Why a request was not approved automatically (SidecarApprovalNote.Id): that it
// was not, then a sentence for each rule that held and for the check's reason.
// They come as warnings.
const (
	SidecarApprovalNoteCheckAsks = "check_asks"
	// What it reaches: another member's agent, enclave or inbox; other people; a
	// place not used before; a target that may have been copied from content of
	// others.
	SidecarApprovalNoteCheckMember         = "check_member"
	SidecarApprovalNoteCheckPeople         = "check_people"
	SidecarApprovalNoteCheckNewDestination = "check_new_destination"
	SidecarApprovalNoteCheckCopied         = "check_copied"
	// A service's call that no rule of its definition names, and one of a
	// definition the person made.
	SidecarApprovalNoteCheckUnclassified  = "check_unclassified"
	SidecarApprovalNoteCheckOwnDefinition = "check_own_definition"
	// It starts a session to type into; goes on with an earlier run; moves data
	// between the person's own and an enclave; gives work to a harness attached
	// from a device.
	SidecarApprovalNoteCheckSession   = "check_session"
	SidecarApprovalNoteCheckContinues = "check_continues"
	SidecarApprovalNoteCheckCrosses   = "check_crosses"
	SidecarApprovalNoteCheckAttached  = "check_attached"
	// Its budget is above what the check may approve.
	SidecarApprovalNoteCheckBudget = "check_budget"
	// What it holds: what looks like a secret, hidden characters, instructions
	// hidden for the agent, a file.
	SidecarApprovalNoteCheckSecret       = "check_secret"
	SidecarApprovalNoteCheckHidden       = "check_hidden"
	SidecarApprovalNoteCheckInstructions = "check_instructions"
	SidecarApprovalNoteCheckFile         = "check_file"
	// The calendar is shared, or may be; a link of an event is flagged.
	SidecarApprovalNoteCheckCalendarShared = "check_calendar_shared"
	SidecarApprovalNoteCheckEventLink      = "check_event_link"
	// Private data to support; a message to support where the person or the team
	// lets an agent work under TEE only.
	SidecarApprovalNoteCheckSupportPrivate = "check_support_private"
	SidecarApprovalNoteCheckSupportTee     = "check_support_tee"
	// This device no longer holds all the run read.
	SidecarApprovalNoteCheckReadMissing = "check_read_missing"
	// Requests like it always come to the person; the check's limit is reached; it
	// asked in this run before; it does not run here; the person has not
	// acknowledged its disclosure.
	SidecarApprovalNoteCheckAlways          = "check_always"
	SidecarApprovalNoteCheckLimit           = "check_limit"
	SidecarApprovalNoteCheckAskedBefore     = "check_asked_before"
	SidecarApprovalNoteCheckUnavailable     = "check_unavailable"
	SidecarApprovalNoteCheckNotAcknowledged = "check_not_acknowledged"
	// the person said of an act in this run, or of one like this, that it should have been asked
	SidecarApprovalNoteCheckMarked = "check_marked"
	// A rule or a reason this build does not name, by its number.
	SidecarApprovalNoteCheckOther = "check_other"
)

// What a note's value is (SidecarApprovalNoteValue.KindId).
const (
	// Text, exactly as the request holds it: on a line of its own
	SidecarApprovalValueContent = "content"
	// Number, a count
	SidecarApprovalValueCount = "count"
	// a line's alone: Number, bytes, which an app shows as the size of a file
	SidecarApprovalValueSize = "size"
	// Number, in unix milliseconds
	SidecarApprovalValueTime = "time"
	// Number, in unix milliseconds of which only the day is shown; Text says it in
	// English
	SidecarApprovalValueDay = "day"
	// Number, in billionths of the currency Text names: USD
	SidecarApprovalValueAmount = "amount"
	// Text, the name of a device of the person's own, on one line, cut, and
	// isolated from the direction of the sentence around it
	SidecarApprovalValueDevice = "device"
	// a line's alone: Text, a member's id. The app shows the name it has for the
	// member beside the id cut short, and the id alone where it has none; the
	// member chose that name, so it never stands in a sentence
	SidecarApprovalValueMember = "member"
	// Of a kind that is none of these an app draws Text, and where that is empty, as
	// a number's is, the field's whole Text: never an empty line.
	// a line's alone: a named choice, whose Id is one of the SidecarApprovalWord*
	// values, each with its words in localizations' approval_word_<id>
	SidecarApprovalValueWord = "word"
	// a line's alone: Text, an id or a hash, in a face of equal width
	SidecarApprovalValueCode = "code"
)

type SidecarApprovalNoteValue struct {
	// its name in the note's words, or for content a SidecarApprovalField* value
	Id string `json:"id"`
	// a SidecarApprovalValue* value
	KindId string `json:"kind_id"`
	Text   string `json:"text"`
	Number int64  `json:"number"`
}

type SidecarApprovalNoteValueList struct {
	exportedList[*SidecarApprovalNoteValue]
}

func NewSidecarApprovalNoteValueList() *SidecarApprovalNoteValueList {
	return &SidecarApprovalNoteValueList{
		exportedList: *newExportedList[*SidecarApprovalNoteValue](),
	}
}

// One sentence of an approval page.
type SidecarApprovalNote struct {
	// a SidecarApprovalNote* value, one this app does not know, or "" for none
	Id string `json:"id"`
	// the number of the event it is about, counted from 1; 0 for the whole item
	EventNumber int64 `json:"event_number"`
	// a SidecarApprovalField* value, "" for none
	FieldId string                        `json:"field_id"`
	Values  *SidecarApprovalNoteValueList `json:"values"`
	// the whole sentence in English
	Text string `json:"text"`
}

type SidecarApprovalNoteList struct {
	exportedList[*SidecarApprovalNote]
}

func NewSidecarApprovalNoteList() *SidecarApprovalNoteList {
	return &SidecarApprovalNoteList{
		exportedList: *newExportedList[*SidecarApprovalNote](),
	}
}

// What a request's page says in words of its own, beside its text.
type SidecarApprovalPage struct {
	// why this device takes no approval of it
	Reasons *SidecarApprovalNoteList `json:"reasons"`
	// what the person can do on a device that takes no yes to it, nil for nothing.
	// It is said there alone (SidecarApprovalDetail.Instead)
	Instead *SidecarApprovalNote `json:"instead"`
	// what this device warns of
	Warnings *SidecarApprovalNoteList `json:"warnings"`
	// what it is about in a few words, whole, "" for nothing a person knows by name
	Subject string `json:"subject"`
	// what approving does
	Meanings *SidecarApprovalNoteList `json:"meanings"`
	// what the request holds, and what of it only support asks for
	Fields        *SidecarApprovalFieldList `json:"fields"`
	SupportFields *SidecarApprovalFieldList `json:"support_fields"`
	// the page, with a calendar write's cards, says all that the item's Text does, and
	// this app has words for every id in it
	Worded bool `json:"worded"`
}

// The notes in a list of their own, which an app may write to; empty for nil.
func (self *SidecarApprovalNoteList) copied() *SidecarApprovalNoteList {
	list := NewSidecarApprovalNoteList()
	if self == nil {
		return list
	}
	for _, note := range self.getAll() {
		list.Add(note.copied())
	}
	return list
}

// nil for nil.
func (self *SidecarApprovalNote) copied() *SidecarApprovalNote {
	if self == nil {
		return nil
	}
	copied := *self
	copied.Values = self.Values.copied()
	return &copied
}

// nil for none.
func (self *SidecarApprovalNoteList) first() *SidecarApprovalNote {
	if self == nil || self.Len() == 0 {
		return nil
	}
	return self.Get(0)
}

func (self *SidecarApprovalNoteValueList) copied() *SidecarApprovalNoteValueList {
	list := NewSidecarApprovalNoteValueList()
	if self == nil {
		return list
	}
	for _, value := range self.getAll() {
		copied := *value
		list.Add(&copied)
	}
	return list
}

// The lines in a list of their own, as the notes' copied is.
func (self *SidecarApprovalFieldList) copied() *SidecarApprovalFieldList {
	list := NewSidecarApprovalFieldList()
	if self == nil {
		return list
	}
	for _, field := range self.getAll() {
		copied := *field
		copied.Values = field.Values.copied()
		list.Add(&copied)
	}
	return list
}
