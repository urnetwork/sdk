//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_cards.go -- what the cards of Pending approvals are made of in every app and on ur.io: a line, a
// row, and a calendar's events (§23.9).

import (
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
		AtMillis:   self.AtMillis,
		EventCount: int64(self.Events.Len()),
		Refused:    self.RefusedText != "",
		CanDecide:  self.CanApprove || self.CanDeny || self.CanRevoke,
		rank:       sidecarApprovalRank(self.KindId),
	}
}

// A line, where it has something to say.
func (self *SidecarApprovalFieldList) addText(labelId string, text string) {
	if text != "" {
		self.Add(&SidecarApprovalField{LabelId: labelId, Text: sidecarShownText(text)})
	}
}

func (self *SidecarApprovalDetail) addField(labelId string, text string) {
	self.Fields.addText(labelId, text)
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
	SourceSender  string      `json:"source_sender,omitempty"`
	SourceSubject string      `json:"source_subject,omitempty"`
	SourceSnippet string      `json:"source_snippet,omitempty"`
	Flags         *StringList `json:"flags"`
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
	// Why this device signs nothing, the link gone or pointing at another calendar; empty where it checked. With it
	// set the item offers deny alone.
	Changed string                           `json:"changed,omitempty"`
	Events  *SidecarCalendarApprovalCardList `json:"events"`
	Flags   *StringList                      `json:"flags"`
}

// A list of the core's strings, never nil.
func sidecarStringListOf(values []string) *StringList {
	list := NewStringList()
	list.addAll(values...)
	return list
}

// The core's cards as the app binds them; nil for none.
func sidecarCalendarCardsOf(cards *sidecar.CalendarActionCards) *SidecarCalendarApprovalCards {
	if cards == nil {
		return nil
	}
	bound := &SidecarCalendarApprovalCards{
		Label:    cards.Label,
		Host:     cards.Host,
		Name:     cards.Name,
		Account:  cards.Account,
		Audience: cards.Audience,
		Changed:  cards.Changed,
		Events:   NewSidecarCalendarApprovalCardList(),
		Flags:    sidecarStringListOf(cards.Flags),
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

func (self *SidecarApprovalDetail) addCalendar(cards *SidecarCalendarApprovalCards) {
	self.addField(SidecarApprovalFieldName, cards.Name)
	self.addField(SidecarApprovalFieldLink, cards.Label)
	self.addField(SidecarApprovalFieldHost, cards.Host)
	self.addField(SidecarApprovalFieldAccount, cards.Account)
	self.addField(SidecarApprovalFieldAudience, cards.Audience)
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
	addShown(self.Flags, cards.Flags)
	for _, card := range cards.Events.getAll() {
		event := &SidecarApprovalEvent{
			Index:       card.Index,
			OperationId: card.Operation,
			Title:       sidecarShownText(card.Title),
			Fields:      NewSidecarApprovalFieldList(),
			Flags:       NewStringList(),
		}
		event.addCard(card)
		addShown(event.Flags, card.Flags)
		self.Events.Add(event)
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
	self.Fields.addText(SidecarApprovalFieldSource, card.Source)
	self.Fields.addText(SidecarApprovalFieldSender, card.SourceSender)
	self.Fields.addText(SidecarApprovalFieldSubject, card.SourceSubject)
	self.Fields.addText(SidecarApprovalFieldSnippet, card.SourceSnippet)
}
