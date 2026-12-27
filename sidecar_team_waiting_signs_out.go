//go:build !ios_extension

package sdk

// sidecar_team_waiting_signs_out.go -- which browsers approving a waiting one
// also signs out (sidecar's identity_signs_out.go): said on the request's page
// before the yes, and what the yes then names.

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// A browser that letting another in signs out.
type SidecarTeamSignedOutBrowser struct {
	SidecarId string `json:"sidecar_id"`
	// its name, or the start of its id: what a colleague calls one is not shown
	Name          string `json:"name"`
	LastUseMillis int64  `json:"last_use_millis"`
}

type SidecarTeamSignedOutBrowserList struct {
	exportedList[*SidecarTeamSignedOutBrowser]
}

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

// Whether the page says something before the yes: what a browser can do, or
// which ones it signs out.
func (self *sidecarTeamAdmission) saysBefore() bool {
	return self.browserNoteId != "" || self.signsOut != ""
}

func (self *SidecarTeamWaitingRequest) setSignsOut(signsOut *sidecar.SidecarSignsOut) {
	self.SignsOutBrowsers = &SidecarTeamSignedOutBrowserList{}
	note := signsOut.Note()
	if note == nil {
		return
	}
	self.SignsOutNoteId, self.SignsOutNoteText, self.SignsOutDays = note.Id, sidecarShownText(note.Text), signsOut.Days
	for _, browser := range signsOut.Browsers {
		self.SignsOutBrowsers.Add(&SidecarTeamSignedOutBrowser{SidecarId: browser.SidecarId.String(), Name: sidecarShownText(browser.Text()), LastUseMillis: browser.LastUseMs})
	}
}
