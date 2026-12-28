//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_team_waiting_signs_out_core.go -- see sidecar_team_waiting_signs_out.go: the core's values, which a page without
// a core doesn't have (sidecar_team_waiting_signs_out_js.go).

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// What approving signs out, as an admission holds it: comparable, "" for none.
func sidecarTeamSignsOutText(signsOut *sidecar.SidecarSignsOut) string {
	if signsOut == nil || len(signsOut.Browsers) == 0 {
		return ""
	}
	text, err := json.Marshal(signsOut)
	if err != nil {
		return ""
	}
	return string(text)
}

// Nil for none.
func (self *sidecarTeamAdmission) signedOut() *sidecar.SidecarSignsOut {
	signsOut := &sidecar.SidecarSignsOut{}
	if self.signsOut == "" || json.Unmarshal([]byte(self.signsOut), signsOut) != nil {
		return nil
	}
	return signsOut
}

func (self *SidecarTeamWaitingRequest) setSignsOut(admission *sidecarTeamAdmission) {
	self.SignsOutBrowsers = &SidecarTeamSignedOutBrowserList{}
	signsOut := admission.signedOut()
	note := signsOut.Note()
	if note == nil {
		return
	}
	self.SignsOutNoteId, self.SignsOutNoteText, self.SignsOutDays = note.Id, sidecarShownText(note.Text), signsOut.Days
	for _, browser := range signsOut.Browsers {
		self.SignsOutBrowsers.Add(&SidecarTeamSignedOutBrowser{SidecarId: browser.SidecarId.String(), Name: sidecarShownText(browser.Text()), LastUseMillis: browser.LastUseMs})
	}
}
