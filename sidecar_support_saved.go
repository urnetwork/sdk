//go:build !ios_extension

package sdk

// sidecar_support_saved.go -- a message to support that isn't sent yet, as the conversation and the form hand it to each
// other. The form also runs in a page's sdk.wasm, where there is no conversation.

import (
	"encoding/json"
	"slices"
)

// What Save keeps of a message not sent yet, in the conversation and in the form without a Sidecar, which keeps
// what it doesn't show.
type sidecarSupportSaved struct {
	Version int    `json:"v"`
	OwnerId string `json:"owner_id"`
	// who wrote it (sidecarSupportViewSource.personId), "" in one an earlier build saved
	PersonId string               `json:"person_id,omitempty"`
	Text     string               `json:"text"`
	Entry    string               `json:"entry"`
	Files    []SidecarSupportFile `json:"files"`
	Checked  bool                 `json:"files_checked"`
	// it was on its way, since then
	SentAtMillis int64 `json:"sent_at_millis"`
}

const sidecarSupportSavedVersion = 1

func (self *sidecarSupportSaved) encode() string {
	if self.OwnerId == "" && self.PersonId == "" || self.Text == "" && self.Entry == "" && len(self.Files) == 0 {
		return ""
	}
	saved := *self
	saved.Version = sidecarSupportSavedVersion
	encoded, err := json.Marshal(&saved)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// What encode wrote, nil for anything else.
func parseSidecarSupportSaved(savedJson string) *sidecarSupportSaved {
	saved := &sidecarSupportSaved{}
	if json.Unmarshal([]byte(savedJson), saved) != nil || saved.Version != sidecarSupportSavedVersion {
		return nil
	}
	return saved
}

// One file of a message: its name and size, never its bytes.
type SidecarSupportFile struct {
	Name string `json:"name"`
	// text, png or jpeg; "" for one that is not sent yet
	TypeId    string `json:"type_id"`
	ByteCount int64  `json:"byte_count"`
	// a file the person is attaching: what names it here, and where the app keeps
	// its copy
	Key  string `json:"key"`
	Path string `json:"path"`
	// this device's logs, which have a row and a switch of their own (SidecarSupportSnapshot.DeviceLogs): the check on the
	// files leaves them as they are
	DeviceLogs bool `json:"device_logs"`
	// a page's, which keeps it nowhere else: nil for one with a Path
	held *sidecarSupportHeldFile
}

type sidecarSupportHeldFile struct {
	data []byte
}

// The files that outlive the screen: one in a page's memory does not.
func sidecarSupportKeptFiles(files []SidecarSupportFile) []SidecarSupportFile {
	return slices.DeleteFunc(slices.Clone(files), func(file SidecarSupportFile) bool { return file.held != nil })
}
