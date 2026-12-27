//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_cards.go -- what the cards of Pending approvals are made of in every app and on ur.io: a line, a
// row, and a calendar's events (§23.9).

import (
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The item as the list has it.
func (self *SidecarApprovalDetail) row() SidecarApprovalRow {
	return SidecarApprovalRow{
		Key:        self.Key,
		KindId:     self.KindId,
		ActionId:   self.ActionId,
		DeviceName: self.DeviceName,
		Subject:    self.Subject,
		AtMillis:   self.AtMillis,
		EventCount: int64(self.Events.Len()),
		Refused:    self.Reasons.Len() != 0,
		Retired:    self.Retired,

		AnswerUnsent: self.AnswerUnsent,

		CanDecide: self.CanApprove || self.CanDeny || self.CanRevoke,
		rank:      sidecarApprovalRank(self.KindId),
	}
}

// Adds a line that is a named choice: its word, and its English.
func (self *SidecarApprovalFieldList) addWord(labelId string, wordId string, text string) {
	field := &SidecarApprovalField{LabelId: labelId, Text: text, Values: NewSidecarApprovalNoteValueList()}
	field.Values.Add(&SidecarApprovalNoteValue{Id: wordId, KindId: SidecarApprovalValueWord, Text: text})
	self.Add(field)
}

// A line, where it has something to say.
func (self *SidecarApprovalFieldList) addText(labelId string, text string) {
	if text != "" {
		self.Add(&SidecarApprovalField{LabelId: labelId, Text: sidecarShownText(text), Values: NewSidecarApprovalNoteValueList()})
	}
}

func (self *SidecarApprovalDetail) addField(labelId string, text string) {
	self.Fields.addText(labelId, text)
}

// One file of a waiting message. json in the C ABI and js.
type SidecarApprovalFileCard struct {
	// Its place in the message, which ReadFile takes.
	Index int64 `json:"index"`
	// Escaped as untrusted text.
	Name string `json:"name"`
	// text, png or jpeg.
	Type      string `json:"type"`
	ByteCount int64  `json:"byte_count"`
	// The hash the request signed, in hex.
	Sha256 string `json:"sha256"`
	// The item's Text holds it whole.
	InText bool `json:"in_text,omitempty"`
	// The person has seen it whole: it is InText, or the app said that it drew it (SidecarApprovals.SayFileShown). An approval
	// of the message waits until each is.
	Shown bool `json:"shown"`
}

// A message's files, in its order.
type SidecarApprovalFileCardList struct {
	exportedList[*SidecarApprovalFileCard]
}

// An empty list.
func NewSidecarApprovalFileCardList() *SidecarApprovalFileCardList {
	return &SidecarApprovalFileCardList{
		exportedList: *newExportedList[*SidecarApprovalFileCard](),
	}
}

// The files of a waiting message as this device can show them.
type SidecarApprovalFiles struct {
	Files *SidecarApprovalFileCardList `json:"files"`
	// Why this device takes no approval of them; empty where it holds each whole.
	Withheld string `json:"withheld,omitempty"`
}

// The core's cards as the app binds them; nil for none.
func sidecarApprovalFilesOf(cards *sidecar.SupportFileCards) *SidecarApprovalFiles {
	if cards == nil {
		return nil
	}
	bound := &SidecarApprovalFiles{Files: NewSidecarApprovalFileCardList(), Withheld: cards.Withheld}
	for _, card := range cards.Files {
		bound.Files.Add(&SidecarApprovalFileCard{
			Index: int64(card.Index), Name: card.Name, Type: card.Type, ByteCount: card.Bytes, Sha256: card.Sha256, InText: card.InText, Shown: card.InText,
		})
	}
	return bound
}

// A list of its own: the app could write to it.
func (self *SidecarApprovalFiles) copied() *SidecarApprovalFiles {
	if self == nil {
		return nil
	}
	copied := &SidecarApprovalFiles{Files: NewSidecarApprovalFileCardList(), Withheld: self.Withheld}
	for _, card := range self.Files.getAll() {
		shown := *card
		copied.Files.Add(&shown)
	}
	return copied
}

// Whether an approval waits for a file that the person hasn't seen yet.
func (self *SidecarApprovalFiles) waits() bool {
	return self != nil && slices.ContainsFunc(self.Files.getAll(), func(file *SidecarApprovalFileCard) bool { return !file.Shown })
}

// The files with none said to be seen but by the message's text: the same request before and after.
func (self *SidecarApprovalFiles) unseen() *SidecarApprovalFiles {
	files := self.copied()
	if files != nil {
		for _, file := range files.Files.getAll() {
			file.Shown = file.InText
		}
	}
	return files
}

// Shows the files that the message names. Where this device can't show one, it takes no approval of the message.
func (self *SidecarApprovalDetail) showFiles(files *SidecarApprovalFiles) {
	self.Files = files
	if files == nil || files.Withheld == "" {
		return
	}
	self.CanApprove = false
	if self.Reasons.Len() == 0 {
		self.Reasons.Add(&SidecarApprovalNote{Id: SidecarApprovalNoteSupportFiles, Text: sidecarShownText(files.Withheld), Values: NewSidecarApprovalNoteValueList()})
	}
}

// Offers nothing of a request that this device's person answered already.
func (self *SidecarApprovalDetail) showUnsent(answerUnsent bool) {
	self.AnswerUnsent = answerUnsent
	if answerUnsent {
		self.CanApprove, self.CanDeny, self.CanRevoke = false, false, false
	}
}

// A change's values before it, on its card.
type SidecarCalendarApprovalBefore struct {
	Title      string      `json:"title,omitempty"`
	Start      string      `json:"start,omitempty"`
	End        string      `json:"end,omitempty"`
	TimeZone   string      `json:"zone,omitempty"`
	AllDay     bool        `json:"all_day,omitempty"`
	Recurrence string      `json:"recurrence,omitempty"`
	Location   string      `json:"location,omitempty"`
	Reminders  *StringList `json:"reminders"`
	Attendees  *StringList `json:"attendees"`
	// Whole, its lines joined by line feeds, each line escaped.
	Description string `json:"description,omitempty"`
}

// One event of a calendar write as its card shows it (§23.9): every string escaped by the core as untrusted text, an
// address's domain in punycode, the description whole.
type SidecarCalendarApprovalCard struct {
	// Its index in the call as made, which DecideEvents names.
	Index int64 `json:"index"`
	// The switch's starting state: on.
	On bool `json:"on"`
	// add, change or remove.
	Operation  string `json:"operation"`
	Uid        string `json:"uid"`
	Occurrence string `json:"occurrence,omitempty"`
	// The revision a change or removal expects.
	Expected   string      `json:"expected,omitempty"`
	Title      string      `json:"title"`
	Start      string      `json:"start,omitempty"`
	End        string      `json:"end,omitempty"`
	TimeZone   string      `json:"zone,omitempty"`
	AllDay     bool        `json:"all_day,omitempty"`
	Recurrence string      `json:"recurrence,omitempty"`
	Location   string      `json:"location,omitempty"`
	Reminders  *StringList `json:"reminders"`
	Attendees  *StringList `json:"attendees"`
	// What the provider will mail, and to whom.
	Mails *StringList `json:"mails"`
	// Whole, its lines joined by line feeds, each line escaped.
	Description string                         `json:"description,omitempty"`
	Before      *SidecarCalendarApprovalBefore `json:"before,omitempty"`
	// The message the agent says the event came from: its claim.
	Source string `json:"source,omitempty"`
	// That message's sender, subject and snippet as this device read them; empty where it read none.
	SourceSender  string `json:"source_sender,omitempty"`
	SourceSubject string `json:"source_subject,omitempty"`
	SourceSnippet string `json:"source_snippet,omitempty"`
	// What the person should notice of the event, and the English sentence of each.
	Warnings *SidecarApprovalNoteList `json:"warnings"`
	Flags    *StringList              `json:"flags"`
}

// A calendar write's cards, in index order.
type SidecarCalendarApprovalCardList struct {
	exportedList[*SidecarCalendarApprovalCard]
}

// An empty list.
func NewSidecarCalendarApprovalCardList() *SidecarCalendarApprovalCardList {
	return &SidecarCalendarApprovalCardList{
		exportedList: *newExportedList[*SidecarCalendarApprovalCard](),
	}
}

// A calendar write's request as the app shows it (§23.9): the calendar by its link's label, provider host and name,
// the account this device read from its own copy of the link, who will see the events, and one card per event.
type SidecarCalendarApprovalCards struct {
	Label   string `json:"label"`
	Host    string `json:"host"`
	Name    string `json:"name"`
	Account string `json:"account,omitempty"`
	// Who will see the events: the sharing or publishing the provider reports, else that anyone who can see the
	// calendar will.
	Audience string `json:"audience"`
	// SidecarApprovalWordCalendarViewers where Audience is that sentence of ours; empty where it is the provider's.
	AudienceWordId string `json:"audience_word_id,omitempty"`
	// Why this device signs nothing, the link gone or pointing at another calendar; empty where it checked. With it
	// set the item offers deny alone.
	Changed string                           `json:"changed,omitempty"`
	Events  *SidecarCalendarApprovalCardList `json:"events"`
	// What the person should notice of the calendar, and the English sentence of each.
	Warnings *SidecarApprovalNoteList `json:"warnings"`
	Flags    *StringList              `json:"flags"`
}

// The core's cards as the app binds them; nil for none.
func sidecarCalendarCardsOf(cards *sidecar.CalendarActionCards) *SidecarCalendarApprovalCards {
	if cards == nil {
		return nil
	}
	bound := &SidecarCalendarApprovalCards{
		Label:          cards.Label,
		Host:           cards.Host,
		Name:           cards.Name,
		Account:        cards.Account,
		Audience:       cards.Audience,
		AudienceWordId: cards.AudienceWord,
		Changed:        cards.Changed,
		Events:         NewSidecarCalendarApprovalCardList(),
		Warnings:       sidecarApprovalNotesOf(cards.Warnings, cards.Flags),
		Flags:          sidecarStringListOf(cards.Flags),
	}
	for _, card := range cards.Events {
		if card == nil {
			continue
		}
		boundCard := &SidecarCalendarApprovalCard{
			Index:         int64(card.Index),
			On:            card.On,
			Operation:     card.Operation,
			Uid:           card.Uid,
			Occurrence:    card.Occurrence,
			Expected:      card.Expected,
			Title:         card.Title,
			Start:         card.Start,
			End:           card.End,
			TimeZone:      card.Zone,
			AllDay:        card.AllDay,
			Recurrence:    card.Recurrence,
			Location:      card.Location,
			Reminders:     sidecarStringListOf(card.Reminders),
			Attendees:     sidecarStringListOf(card.Attendees),
			Mails:         sidecarStringListOf(card.Mails),
			Description:   strings.Join(card.Description, "\n"),
			Source:        card.Source,
			SourceSender:  card.SourceSender,
			SourceSubject: card.SourceSubject,
			SourceSnippet: card.SourceSnippet,
			Warnings:      sidecarApprovalNotesOf(card.Warnings, card.Flags),
			Flags:         sidecarStringListOf(card.Flags),
		}
		if before := card.Before; before != nil {
			boundCard.Before = &SidecarCalendarApprovalBefore{
				Title:       before.Title,
				Start:       before.Start,
				End:         before.End,
				TimeZone:    before.Zone,
				AllDay:      before.AllDay,
				Recurrence:  before.Recurrence,
				Location:    before.Location,
				Reminders:   sidecarStringListOf(before.Reminders),
				Attendees:   sidecarStringListOf(before.Attendees),
				Description: strings.Join(before.Description, "\n"),
			}
		}
		bound.Events.Add(boundCard)
	}
	return bound
}

func (self *SidecarApprovalDetail) addCalendar(cards *SidecarCalendarApprovalCards, names map[sidecar.Id]string) {
	self.addField(SidecarApprovalFieldName, cards.Name)
	self.addField(SidecarApprovalFieldLink, cards.Label)
	self.addField(SidecarApprovalFieldHost, cards.Host)
	self.addField(SidecarApprovalFieldAccount, cards.Account)
	if cards.Account == "" {
		self.Fields.addWord(SidecarApprovalFieldAccount, SidecarApprovalWordNotRead, "not read on this device")
	}
	if cards.AudienceWordId != "" {
		self.Fields.addWord(SidecarApprovalFieldAudience, cards.AudienceWordId, cards.Audience)
	} else {
		self.addField(SidecarApprovalFieldAudience, cards.Audience)
	}
	if self.RefusedText == "" {
		// the link moved: the item offers a denial alone
		self.RefusedText = sidecarShownText(cards.Changed)
	}
	addShown := func(list *StringList, texts *StringList) {
		if texts != nil {
			for _, text := range texts.getAll() {
				list.Add(sidecarShownText(text))
			}
		}
	}
	self.Warnings = sidecarApprovalNotesShown(cards.Warnings, names)
	addShown(self.Flags, cards.Flags)
	for _, card := range cards.Events.getAll() {
		event := &SidecarApprovalEvent{
			Index:       card.Index,
			OperationId: card.Operation,
			Title:       sidecarShownText(card.Title),
			Fields:      NewSidecarApprovalFieldList(),
			Warnings:    sidecarApprovalNotesShown(card.Warnings, names),
			Flags:       NewStringList(),
		}
		event.addCard(card)
		addShown(event.Flags, card.Flags)
		self.Events.Add(event)
	}
}

// What the page says in words of its own, after the calendar's: the notes about
// one event are on that event's card. Why the item was refused, and why the
// calendar link does not check, are said once, a reason with no id where the
// core gave none. A reason keeps Approve away, one this app does not know too.
// unread: the item is a request this device could not read at all, which has no
// page and no text, only that reason.
func (self *SidecarApprovalDetail) addPage(page *SidecarApprovalPage, names map[sidecar.Id]string, unread bool) {
	if page != nil {
		self.Subject = sidecarShownText(page.Subject)
		self.Reasons = sidecarApprovalNotesShown(page.Reasons, names)
		self.Meanings = sidecarApprovalNotesShown(page.Meanings, names)
		if page.Instead != nil {
			instead := NewSidecarApprovalNoteList()
			instead.Add(page.Instead)
			self.Instead = sidecarApprovalNotesShown(instead, names).first()
		}
		for _, note := range sidecarApprovalNotesShown(page.Warnings, names).getAll() {
			if note.EventNumber == 0 && !slices.ContainsFunc(self.Warnings.getAll(), func(held *SidecarApprovalNote) bool {
				return held.Id == note.Id && held.Text == note.Text
			}) {
				self.Warnings.Add(note)
			}
		}
		self.Fields.addShown(page.Fields, names)
		self.SupportFields.addShown(page.SupportFields, names)
		self.Worded = page.Worded
	}
	if self.RefusedText != "" && !slices.ContainsFunc(self.Reasons.getAll(), func(held *SidecarApprovalNote) bool {
		return held.Text == self.RefusedText
	}) {
		reason := &SidecarApprovalNote{Text: self.RefusedText, Values: NewSidecarApprovalNoteValueList()}
		self.Worded = unread && self.Text == ""
		if unread {
			reason.Id = SidecarApprovalNoteRequestUnread
		}
		self.Reasons.Add(reason)
	}
	if self.Reasons.Len() != 0 {
		self.CanApprove = false
	}
}

func sidecarApprovalLines(list *StringList) string {
	if list == nil {
		return ""
	}
	return strings.Join(list.getAll(), "\n")
}

// An event's lines, each with what it replaces where it changes one.
func (self *SidecarApprovalEvent) addCard(card *SidecarCalendarApprovalCard) {
	before := card.Before
	change := func(labelId string, text string, was func(before *SidecarCalendarApprovalBefore) string) {
		if before == nil {
			self.Fields.addText(labelId, text)
			return
		}
		if held := was(before); text != "" || held != "" {
			self.Fields.Add(&SidecarApprovalField{
				LabelId: labelId, Text: sidecarShownText(text), Before: sidecarShownText(held), Changes: text != held,
				Values: NewSidecarApprovalNoteValueList(),
			})
		}
	}
	allDay := func(allDay bool) string {
		if allDay {
			return "true"
		}
		return ""
	}
	self.Fields.addText(SidecarApprovalFieldEventId, card.Uid)
	self.Fields.addText(SidecarApprovalFieldOccurrence, card.Occurrence)
	self.Fields.addText(SidecarApprovalFieldRevision, card.Expected)
	change(SidecarApprovalFieldTitle, card.Title, func(before *SidecarCalendarApprovalBefore) string { return before.Title })
	change(SidecarApprovalFieldStart, card.Start, func(before *SidecarCalendarApprovalBefore) string { return before.Start })
	change(SidecarApprovalFieldEnd, card.End, func(before *SidecarCalendarApprovalBefore) string { return before.End })
	change(SidecarApprovalFieldZone, card.TimeZone, func(before *SidecarCalendarApprovalBefore) string { return before.TimeZone })
	change(SidecarApprovalFieldAllDay, allDay(card.AllDay), func(before *SidecarCalendarApprovalBefore) string { return allDay(before.AllDay) })
	change(SidecarApprovalFieldRecurrence, card.Recurrence, func(before *SidecarCalendarApprovalBefore) string { return before.Recurrence })
	change(SidecarApprovalFieldLocation, card.Location, func(before *SidecarCalendarApprovalBefore) string { return before.Location })
	change(SidecarApprovalFieldReminders, sidecarApprovalLines(card.Reminders), func(before *SidecarCalendarApprovalBefore) string { return sidecarApprovalLines(before.Reminders) })
	change(SidecarApprovalFieldAttendees, sidecarApprovalLines(card.Attendees), func(before *SidecarCalendarApprovalBefore) string { return sidecarApprovalLines(before.Attendees) })
	change(SidecarApprovalFieldDescription, card.Description, func(before *SidecarCalendarApprovalBefore) string { return before.Description })
	self.Fields.addText(SidecarApprovalFieldMails, sidecarApprovalLines(card.Mails))
	if card.Mails == nil || card.Mails.Len() == 0 {
		self.Fields.addWord(SidecarApprovalFieldMails, SidecarApprovalWordNobody, "no one")
	}
	self.Fields.addText(SidecarApprovalFieldSource, card.Source)
	self.Fields.addText(SidecarApprovalFieldSender, card.SourceSender)
	self.Fields.addText(SidecarApprovalFieldSubject, card.SourceSubject)
	self.Fields.addText(SidecarApprovalFieldSnippet, card.SourceSnippet)
}
