//go:build !ios_extension && !js

package sdk

// sidecar_approvals_view_source.go -- Pending approvals over one Sidecar, on its
// core or its daemon (SidecarApprovals).

import (
	"context"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/urnetwork/sidecar"
)

type sidecarApprovalsCoreSource struct {
	owner *Sidecar

	stateLock sync.Mutex
	// what the approvals' own reader last told, until it is taken: the change it
	// tells of is not read twice
	told []*SidecarApprovalItem
}

// Opens Pending approvals for the member signed in to api. It shows nothing once
// they are not.
func (self *Sidecar) OpenApprovalsViewController(api *Api) *SidecarApprovalsViewController {
	return newSidecarApprovalsViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarApprovalsCoreSource{owner: self},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

type sidecarApprovalsHears struct {
	source  *sidecarApprovalsCoreSource
	changed func()
}

func (self *sidecarApprovalsHears) ApprovalsChanged(pending *SidecarApprovalList) {
	// an empty list was told too
	self.source.tell(append([]*SidecarApprovalItem{}, pending.getAll()...))
	self.changed()
}

func (self *sidecarApprovalsCoreSource) tell(items []*SidecarApprovalItem) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.told = items
}

func (self *sidecarApprovalsCoreSource) takeTold() []*SidecarApprovalItem {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	told := self.told
	self.told = nil
	return told
}

// See sidecarApprovalsViewSource.
func (self *sidecarApprovalsCoreSource) follow(ctx context.Context, changed func()) {
	self.takeTold()
	if approvals := self.owner.GetApprovals(); approvals != nil {
		context.AfterFunc(ctx, approvals.AddPendingListener(&sidecarApprovalsHears{source: self, changed: changed}).Close)
	}
}

// See sidecarApprovalsViewSource. What was decided here is left out while the
// core still lists it. A device's name is of this member's own devices; when
// they cannot be read there are no names.
func (self *sidecarApprovalsCoreSource) pending(ctx context.Context) ([]*sidecarApprovalCard, error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.ReadTimeout)
	defer cancel()
	items := self.takeTold()
	if items == nil {
		var err error
		if items, err = approvals.backend.pending(ctx, true); err != nil {
			return nil, err
		}
		approvals.bindDeliveries(items)
	}
	items = slices.DeleteFunc(items, func(item *SidecarApprovalItem) bool {
		return item.ApprovalId != nil && approvals.isDecided(sidecar.Id(item.ApprovalId.id))
	})
	return sidecarApprovalCardsOf(items, approvals.deviceNames(ctx)), nil
}

// The names of this member's own devices, none where they cannot be read.
func (self *SidecarApprovals) deviceNames(ctx context.Context) map[sidecar.Id]string {
	names := map[sidecar.Id]string{}
	devices, err := self.backend.devices(ctx)
	if err != nil {
		return names
	}
	for _, device := range devices {
		if device != nil && device.SidecarId != nil {
			names[sidecar.Id(device.SidecarId.id)] = sidecarShownText(device.Name)
		}
	}
	return names
}

// See sidecarApprovalsViewSource.
func (self *sidecarApprovalsCoreSource) decide(ctx context.Context, card *sidecarApprovalCard, decision string, eventIndexes []int64) (sidecarApprovalAnswer, error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return sidecarApprovalAnswer{}, &sidecarReadError{state: SidecarReadUnavailable}
	}
	var selected []uint32
	for _, index := range eventIndexes {
		selected = append(selected, uint32(index))
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.CallTimeout)
	defer cancel()
	return sidecarApprovalAnswerOf(approvals.decideShown(ctx, card.proof.(*SidecarApprovalItem), decision, selected)), nil
}

func sidecarApprovalAnswerOf(result *SidecarResult) sidecarApprovalAnswer {
	outcomeId := SidecarApprovalsOutcomeRefused
	switch {
	case result.Ok && strings.HasPrefix(result.Value, sidecarAuthorityPendingPrefix):
		outcomeId = SidecarApprovalsOutcomeCosign
	case result.Ok:
		outcomeId = SidecarApprovalsOutcomeDone
	default:
		switch result.Code {
		case SidecarCodeApprovalUnknown, SidecarCodeApprovalDecided:
			outcomeId = SidecarApprovalsOutcomeChanged
		case SidecarCodeRevokeCancelled:
			outcomeId = SidecarApprovalsOutcomePresence
		case SidecarCodeApprovalNotEligible, SidecarCodeApprovalAuthority:
			outcomeId = SidecarApprovalsOutcomeNotHere
		case SidecarCodeUnavailable:
			outcomeId = SidecarApprovalsOutcomeUnknown
		}
	}
	answer := sidecarApprovalAnswer{outcomeId: outcomeId}
	if outcomeId == SidecarApprovalsOutcomeRefused {
		answer.text = sidecarShownText(result.Message)
	}
	return answer
}

// Each kind's place: what is about who may enter comes before what an agent
// asks, and that before access.
func sidecarApprovalRank(kind string) int {
	switch kind {
	case SidecarApprovalKindRequest:
		return 1
	case SidecarApprovalKindAccessRequest:
		return 2
	}
	return 0
}

// The items as they are shown. One with no id, or of an id that two items have,
// takes no decision.
func sidecarApprovalCardsOf(items []*SidecarApprovalItem, names map[sidecar.Id]string) []*sidecarApprovalCard {
	counts := map[sidecar.Id]int{}
	for _, item := range items {
		if item != nil && item.ApprovalId != nil {
			counts[sidecar.Id(item.ApprovalId.id)] += 1
		}
	}
	cards := []*sidecarApprovalCard{}
	keyCounts := map[string]int{}
	for _, item := range items {
		if item == nil {
			continue
		}
		card := sidecarApprovalCardOf(item, names)
		keyCounts[card.row.Key] += 1
		if keyCount := keyCounts[card.row.Key]; 1 < keyCount {
			card.row.Key += ":" + strconv.Itoa(keyCount)
		}
		card.detail.Key = card.row.Key
		if item.ApprovalId == nil || counts[sidecar.Id(item.ApprovalId.id)] != 1 {
			card.row.CanDecide = false
			card.detail.CanApprove, card.detail.CanDeny, card.detail.CanRevoke = false, false, false
		}
		cards = append(cards, card)
	}
	return cards
}

func sidecarApprovalIdText(id *Id) string {
	if id == nil {
		return ""
	}
	return id.String()
}

func sidecarApprovalCardOf(item *SidecarApprovalItem, names map[sidecar.Id]string) *sidecarApprovalCard {
	name := ""
	if item.SidecarId != nil {
		name = names[sidecar.Id(item.SidecarId.id)]
	}
	offers := func(decision string) bool {
		return item.Decisions != nil && item.Decisions.Contains(decision)
	}
	approvalId := sidecarApprovalIdText(item.ApprovalId)
	key := item.Kind + ":" + approvalId
	if approvalId == "" {
		// one this device shows refused
		key += sidecarApprovalIdText(item.SidecarId) + ":" + strconv.FormatInt(item.RaisedMillis, 10)
	}
	detail := SidecarApprovalDetail{
		Key:           key,
		KindId:        item.Kind,
		ActionId:      item.Action,
		ApprovalId:    approvalId,
		DeviceName:    name,
		DeviceId:      sidecarApprovalIdText(item.SidecarId),
		MemberId:      sidecarApprovalIdText(item.MemberId),
		AtMillis:      item.RaisedMillis,
		SafetyNumber:  sidecarSafetyNumberLines(item.SafetyNumber),
		Text:          sidecarShownText(item.Text),
		UseCount:      item.Uses,
		Template:      item.Template,
		RefusedText:   sidecarShownText(item.Refused),
		Fields:        NewSidecarApprovalFieldList(),
		SupportFields: NewSidecarApprovalFieldList(),
		Reasons:       NewSidecarApprovalNoteList(),
		Warnings:      NewSidecarApprovalNoteList(),
		Meanings:      NewSidecarApprovalNoteList(),
		Flags:         NewStringList(),
		Events:        NewSidecarApprovalEventList(),
		Workers:       NewSidecarApprovalWorkerList(),
		CanApprove:    offers(SidecarDecisionApprove),
		CanDeny:       offers(SidecarDecisionDeny),
		CanRevoke:     offers(SidecarDecisionRevoke),
	}
	if (item.Kind == SidecarApprovalKindAdmission || item.Kind == SidecarApprovalKindAdmissionAlarm) && detail.SafetyNumber == "" {
		// a device is let in only by a number the person compared
		detail.CanApprove = false
	}
	if item.Kind == SidecarApprovalKindAdmission {
		detail.Meanings = sidecarApprovalNotesOf([]*sidecar.ApprovalNote{sidecar.ApprovalAdmissionMeaning()}, nil)
	}
	card := &sidecarApprovalCard{proof: item}
	if len(item.ProposalId) != 0 {
		detail.addField(SidecarApprovalFieldProposal, hex.EncodeToString(item.ProposalId))
	}
	if item.AccessRequest != nil {
		detail.addAccess(item.AccessRequest)
	}
	if item.Calendar != nil {
		detail.addCalendar(item.Calendar, names)
		for _, event := range detail.Events.getAll() {
			card.eventIndexes = append(card.eventIndexes, event.Index)
		}
	}
	detail.addPage(item.Page, names)
	if item.Cleanup != nil {
		detail.AsksPresence = item.Cleanup.Presence
		for _, worker := range item.Cleanup.Workers.getAll() {
			detail.Workers.Add(&SidecarApprovalWorker{
				DeviceId:         sidecarApprovalIdText(worker.SidecarId),
				MemberId:         sidecarApprovalIdText(worker.MemberId),
				AdmittedAtMillis: worker.AdmittedMillis,
				ChangedAtMillis:  worker.LastChangeMillis,
				SignatureCount:   int64(worker.Signatures),
			})
		}
	} else if item.Kind == SidecarApprovalKindAdmissionsNearCap {
		// the list a revocation signs could not be shown
		detail.CanRevoke = false
	}
	if events := detail.Events.getAll(); detail.Subject == "" && len(events) != 0 {
		detail.Subject = events[0].Title
	}
	card.detail = detail
	card.row = SidecarApprovalRow{
		Key:        detail.Key,
		KindId:     detail.KindId,
		ActionId:   detail.ActionId,
		DeviceName: detail.DeviceName,
		Subject:    detail.Subject,
		AtMillis:   detail.AtMillis,
		EventCount: int64(detail.Events.Len()),
		Refused:    detail.Reasons.Len() != 0,
		CanDecide:  detail.CanApprove || detail.CanDeny || detail.CanRevoke,
		rank:       sidecarApprovalRank(item.Kind),
	}
	return card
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

func (self *SidecarApprovalDetail) addAccess(request *SidecarAccessRequest) {
	target := request.TargetKind
	switch {
	case request.RepoId != nil:
		target += " " + request.RepoId.String()
	case request.WorkerSidecarId != nil:
		target += " " + request.WorkerSidecarId.String()
	case len(request.SocketToken) != 0:
		target += " " + hex.EncodeToString(request.SocketToken)
	}
	self.addField(SidecarApprovalFieldTarget, target)
	self.addField(SidecarApprovalFieldAccess, request.Access)
	if request.TcpPorts != nil {
		ports := []string{}
		for _, port := range request.TcpPorts.getAll() {
			ports = append(ports, strconv.Itoa(port))
		}
		self.addField(SidecarApprovalFieldPorts, strings.Join(ports, ", "))
	}
	self.addField(SidecarApprovalFieldFor, sidecarApprovalIdText(request.SubjectId))
	self.addField(SidecarApprovalFieldFiledBy, request.FiledBy)
	if request.GrantExpiresMillis != 0 {
		self.addField(SidecarApprovalFieldUntil, strconv.FormatInt(request.GrantExpiresMillis, 10))
	}
	if request.Tainted {
		self.addField(SidecarApprovalFieldTainted, "true")
	}
	if request.UntrustedText != nil {
		for _, field := range request.UntrustedText.getAll() {
			self.addField(SidecarApprovalFieldReason, field.Value)
		}
	}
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
func (self *SidecarApprovalDetail) addPage(page *SidecarApprovalPage, names map[sidecar.Id]string) {
	if page != nil {
		self.Subject = sidecarShownText(page.Subject)
		self.Reasons = sidecarApprovalNotesShown(page.Reasons, names)
		self.Meanings = sidecarApprovalNotesShown(page.Meanings, names)
		for _, note := range sidecarApprovalNotesShown(page.Warnings, names).getAll() {
			if note.EventNumber == 0 && !slices.ContainsFunc(self.Warnings.getAll(), func(held *SidecarApprovalNote) bool {
				return held.Id == note.Id && held.Text == note.Text
			}) {
				self.Warnings.Add(note)
			}
		}
		self.Fields.addShown(page.Fields, names)
		self.SupportFields.addShown(page.SupportFields, names)
	}
	if self.RefusedText != "" && !slices.ContainsFunc(self.Reasons.getAll(), func(held *SidecarApprovalNote) bool {
		return held.Text == self.RefusedText
	}) {
		self.Reasons.Add(&SidecarApprovalNote{Text: self.RefusedText, Values: NewSidecarApprovalNoteValueList()})
	}
	if self.Reasons.Len() != 0 {
		self.CanApprove = false
	}
}

// The notes as the page draws them: every text as a screen may draw it, and a
// device by its name. names are this member's own devices.
func sidecarApprovalNotesShown(notes *SidecarApprovalNoteList, names map[sidecar.Id]string) *SidecarApprovalNoteList {
	list := notes.copied()
	for _, note := range list.getAll() {
		note.Text = sidecarShownText(note.Text)
		note.Values.show(names)
	}
	return list
}

// Each value as a screen may draw it, a device by its name.
func (self *SidecarApprovalNoteValueList) show(names map[sidecar.Id]string) {
	for _, value := range self.getAll() {
		if value.KindId == SidecarApprovalValueDevice {
			value.Text = sidecarApprovalDeviceText(value.Text, names)
		} else {
			value.Text = sidecarShownText(value.Text)
		}
	}
}

// Adds the page's lines as they are drawn. In the English of a line a device
// goes by its name too.
func (self *SidecarApprovalFieldList) addShown(fields *SidecarApprovalFieldList, names map[sidecar.Id]string) {
	for _, field := range fields.copied().getAll() {
		text := sidecarShownText(field.Text)
		for _, value := range field.Values.getAll() {
			if value.KindId == SidecarApprovalValueDevice && value.Text != "" {
				text = strings.ReplaceAll(text, value.Text, sidecarApprovalDeviceText(value.Text, names))
			}
		}
		field.Values.show(names)
		field.Name, field.Text = sidecarShownText(field.Name), text
		self.Add(field)
	}
}

// The most letters of a device's name that stand in a sentence.
const sidecarApprovalDeviceMaxRunes = 40

// The name of the device of id in a sentence of ours: one line, cut, with no
// character that can't be seen, and isolated, so that it turns nothing around
// it. A device that is not this member's own goes by the start of its id: its
// name is another person's words.
func sidecarApprovalDeviceText(id string, names map[sidecar.Id]string) string {
	name := ""
	if deviceId, err := sidecar.ParseId(id); err == nil {
		name = names[deviceId]
	}
	seen := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, name)
	shown := []rune(strings.Join(strings.Fields(seen), " "))
	if len(shown) == 0 {
		shown = []rune(sidecarShownText(id))
		shown = shown[:min(8, len(shown))]
	}
	if sidecarApprovalDeviceMaxRunes < len(shown) {
		shown = append(shown[:sidecarApprovalDeviceMaxRunes-1], '…')
	}
	return "\u2068" + string(shown) + "\u2069"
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
