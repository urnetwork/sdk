//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_signs_out.go -- what letting a browser in signs out besides,
// said before the yes (sidecar's identity_signs_out.go): one sentence among
// what approving does, with the browser's name and last use, or with how many
// there are, each of whom then has a line of its own.

import (
	"github.com/urnetwork/sidecar"
)

// The sentence (SidecarApprovalNote.Id in SidecarApprovalDetail.Meanings), with
// its words in localizations' approval_note_<id>.
const (
	// One browser of the person's own, with the values device and day; several,
	// with the values count and days, whose words are by count.
	SidecarApprovalNoteSignsOutBrowser  = "signs_out_browser"
	SidecarApprovalNoteSignsOutBrowsers = "signs_out_browsers"
	// The same of somebody else's, whom an admin lets in.
	SidecarApprovalNoteSignsOutTheirBrowser  = "signs_out_their_browser"
	SidecarApprovalNoteSignsOutTheirBrowsers = "signs_out_their_browsers"
)

// The line of each of several browsers, with the values device and day.
const SidecarApprovalFieldSignsOut = "signs_out"

// Number, unix milliseconds of which only the day is shown; Text says it in
// English.
const SidecarApprovalValueDay = "day"

// Says which browsers approving signs out, nothing where it signs out nobody.
// names are this member's own devices.
func (self *SidecarApprovalDetail) addSignsOut(signsOut *sidecar.SidecarSignsOut, names map[sidecar.Id]string) {
	note := signsOut.Note()
	if note == nil {
		return
	}
	self.Meanings.addAll(sidecarApprovalNotesShown(sidecarApprovalNotesOf([]*sidecar.ApprovalNote{note}, nil), names).getAll()...)
	for index, line := range signsOut.Lines() {
		field := &SidecarApprovalField{LabelId: SidecarApprovalFieldSignsOut, Name: "Also signs out", Text: sidecarShownText(line),
			Values: sidecarApprovalValuesOf(signsOut.Browsers[index].Values())}
		field.Values.show(names)
		self.Fields.Add(field)
	}
}
