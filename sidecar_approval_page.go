//go:build !ios_extension && (!js || sidecar_page)

package sdk

// A request's page as the core made it (owner decision 1161), in the app's own
// lists, and those as a screen may draw them. The Approvals page, an agent's
// approvals and the card in a run take it from here.

import (
	"slices"
	"strings"
	"unicode"

	"github.com/urnetwork/sidecar"
)

// The core's page of a request as the app binds it; nil for none.
func sidecarApprovalPageOf(page *sidecar.ApprovalPage, cards *sidecar.CalendarActionCards) *SidecarApprovalPage {
	if page == nil {
		return nil
	}
	bound := &SidecarApprovalPage{
		Subject:       page.Subject,
		Reasons:       sidecarApprovalNotesOf(page.Reasons, nil),
		Warnings:      sidecarApprovalNotesOf(page.Warnings, nil),
		Meanings:      sidecarApprovalNotesOf(page.Meanings, nil),
		Fields:        NewSidecarApprovalFieldList(),
		SupportFields: NewSidecarApprovalFieldList(),
		Worded:        page.Worded(cards),
	}
	bound.Instead = sidecarApprovalNotesOf([]*sidecar.ApprovalNote{page.Instead}, nil).first()
	for _, line := range page.Lines {
		if line == nil {
			continue
		}
		field := &SidecarApprovalField{LabelId: line.Id, Name: line.Name, Text: line.Text(), Outside: line.Outside,
			EntryNumber: int64(line.Entry), Values: sidecarApprovalValuesOf(line.Values)}
		if line.Support {
			bound.SupportFields.Add(field)
		} else {
			bound.Fields.Add(field)
		}
	}
	return bound
}

// The core's notes as the app binds them, never nil. A sentence no note holds, as a core that predates the notes sends
// them all, is a note without an id: the app shows it as it is, never nothing.
func sidecarApprovalNotesOf(notes []*sidecar.ApprovalNote, sentences []string) *SidecarApprovalNoteList {
	list, said := NewSidecarApprovalNoteList(), []string{}
	for _, note := range notes {
		if note == nil {
			continue
		}
		list.Add(&SidecarApprovalNote{Id: note.Id, EventNumber: int64(note.Event), FieldId: note.Field, Text: note.Text,
			Values: sidecarApprovalValuesOf(note.Values)})
		said = append(said, note.Text)
	}
	for _, sentence := range sentences {
		if !slices.Contains(said, sentence) {
			list.Add(&SidecarApprovalNote{Text: sentence, Values: NewSidecarApprovalNoteValueList()})
		}
	}
	return list
}

func sidecarApprovalValuesOf(values []*sidecar.ApprovalNoteValue) *SidecarApprovalNoteValueList {
	list := NewSidecarApprovalNoteValueList()
	for _, value := range values {
		if value != nil {
			list.Add(&SidecarApprovalNoteValue{Id: value.Id, KindId: value.Kind, Text: value.Text, Number: value.Number})
		}
	}
	return list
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
