//go:build !ios_extension

package sdk

// sidecar_team_waiting_signs_out.go -- which browsers approving a waiting one
// also signs out (sidecar's identity_signs_out.go): said on the request's page
// before the yes, and what the yes then names (sidecar_team_waiting_signs_out_core.go).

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

// Whether the page says something before the yes: what a browser can do, or
// which ones it signs out.
func (self *sidecarTeamAdmission) saysBefore() bool {
	return self.browserNoteId != "" || self.signsOut != ""
}
