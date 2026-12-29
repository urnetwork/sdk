//go:build !ios_extension && (!js || sidecar_page)

// The app's editor talks to its own network. Selection and platform
// pickers are UI acts and never originate in an agent's messages.
package sdk

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// A host displays the system picker and reports the selected destination
// as {"kind":"share"|"folder"|"download","target":"..."}. A picker the
// person closed answers "", and an error is a copy that could not be made.
// Content is base64, and any staging file is private.
type SidecarFileHost interface {
	Share(fileJson string) (string, error)
	Export(fileJson string) (string, error)
}

// The person closed the picker, so nothing left and nothing failed.
var errFilePickerClosed = fmt.Errorf("%w: the picker was closed", sidecar.ErrFileExportCanceled)

// No contents or local path travel on the notification channel.
type SidecarFilesListener interface{ OnFileEvent(eventJson string) }

// The pointer makes two registrations of the same listener independent.
type sidecarFileListen struct{ listener SidecarFilesListener }

// The host and the listeners belong to the network handle, so two views
// can use separate Files() handles and observe each other's edits.
type sidecarFileUi struct {
	host      SidecarFileHost
	listeners map[*sidecarFileListen]struct{}
}

// Set or detach the platform picker.
func (self *Sidecar) SetFileHost(host SidecarFileHost) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.closed {
		self.fileUi.host = host
	}
}

// A subscription can remove itself from inside the callback.
func (self *SidecarFiles) AddListener(listener SidecarFilesListener) Sub {
	owner := self.owner
	owner.stateLock.Lock()
	defer owner.stateLock.Unlock()
	if owner.closed || listener == nil {
		return newSub(func() {})
	}
	if owner.fileUi.listeners == nil {
		owner.fileUi.listeners = map[*sidecarFileListen]struct{}{}
	}
	entry := &sidecarFileListen{listener: listener}
	owner.fileUi.listeners[entry] = struct{}{}
	return newSub(func() { owner.stateLock.Lock(); defer owner.stateLock.Unlock(); delete(owner.fileUi.listeners, entry) })
}

// Emit a session state without copying the draft into a callback.
func (self *SidecarFiles) notify(id, state string) {
	owner := self.owner
	owner.stateLock.Lock()
	listeners := []SidecarFilesListener{}
	for entry := range owner.fileUi.listeners {
		listeners = append(listeners, entry.listener)
	}
	owner.stateLock.Unlock()
	data, _ := json.Marshal(struct {
		SessionId string `json:"session_id"`
		State     string `json:"state"`
	}{SessionId: id, State: state})
	for _, listener := range listeners {
		if owner.ctx.Err() == nil {
			listener.OnFileEvent(string(data))
		}
	}
}

// The links of a run's nodes, for the chips a session draws on its own
// text. A tap passes a link's run, node and place to Card.
func (self *SidecarFiles) Mentions(runId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if runId == "" {
			return "", errors.New("invalid run")
		}
		answer, err := self.call("files.mentions", &sidecar.FileEditorCall{FileOpenArgs: sidecar.FileOpenArgs{Run: runId}})
		if err != nil {
			return "", err
		}
		mentions := answer.Mentions
		if mentions == nil {
			mentions = []*sidecar.FileMention{}
		}
		data, err := json.Marshal(mentions)
		return string(data), err
	})
}

// A path, words or a tapped mention select a card. A draft is reopened by Open.
func (self *SidecarFiles) Card(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var args sidecar.FileOpenArgs
		if err := sidecarComputeDecode(requestJson, &args); err != nil || !args.SelectsCard() || args.DraftId != "" || args.Restore {
			return "", errors.New("invalid card selection")
		}
		answer, err := self.call("files.card", &sidecar.FileEditorCall{FileOpenArgs: args, Documents: true})
		if err != nil {
			return "", err
		}
		if answer.Card == nil {
			return "", errors.New("missing file card")
		}
		data, err := json.Marshal(answer.Card)
		return string(data), err
	})
}

// The card of a path a run's message names, nil unless it names one file now. The
// agent's folder is where a path that is no ur:// link starts. It asks the core, so
// call it off the main thread.
func (self *SidecarFiles) FileCard(path string, agentId string) *FileEditorCard {
	return fileViewCardOf(self.Card, path, agentId)
}

// Start on the selected file’s current version or a retained draft.
func (self *SidecarFiles) Open(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var args sidecar.FileOpenArgs
		if err := sidecarComputeDecode(requestJson, &args); err != nil || args.Path == "" || args.Query != "" {
			return "", errors.New("invalid file selection")
		}
		return self.edit("files.open", &sidecar.FileEditorCall{FileOpenArgs: args})
	})
}

// On conflict choose mine, theirs, copy or resolve. Only resolve takes
// new text. An ordinary save has an empty choice.
func (self *SidecarFiles) Save(sessionId, text, choice string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.edit("files.save", &sidecar.FileEditorCall{SessionId: sessionId, Text: text, Choice: choice})
	})
}

// Opens a file whatever it is, with its bytes where it isn't text.
func (self *SidecarFiles) openDocument(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var args sidecar.FileOpenArgs
		if err := sidecarComputeDecode(requestJson, &args); err != nil || args.Path == "" || args.Query != "" {
			return "", errors.New("invalid file selection")
		}
		return self.edit("files.open", &sidecar.FileEditorCall{FileOpenArgs: args, Documents: true})
	})
}

func (self *SidecarFiles) draftDocument(sessionId string, change *fileViewChange) error {
	_, err := traceWithReturnError(func() (string, error) {
		_, err := self.call("files.draft", &sidecar.FileEditorCall{SessionId: sessionId, Documents: true, Steps: change.steps, Content: change.content})
		if err == nil {
			self.notify(sessionId, "draft")
		}
		return "", err
	})
	return err
}

func (self *SidecarFiles) saveDocument(sessionId string, change *fileViewChange, choice string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.edit("files.save", &sidecar.FileEditorCall{SessionId: sessionId, Documents: true, Steps: change.steps, Content: change.content, Name: change.name, Choice: choice})
	})
}

// Return the text, state and token only to the initiating editor.
func (self *SidecarFiles) edit(method string, args *sidecar.FileEditorCall) (string, error) {
	answer, err := self.call(method, args)
	if err != nil {
		return "", err
	}
	result := answer.Editor
	if result == nil || result.SessionId == "" || args.SessionId != "" && args.SessionId != result.SessionId {
		return "", errors.New("invalid editor reply")
	}
	self.notify(result.SessionId, result.State)
	data, err := json.Marshal(result)
	return string(data), err
}

// Check for a parked writer or a new authorized revision. Status
// never changes the version a subsequent Save will compare against.
func (self *SidecarFiles) Status(sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		answer, err := self.call("files.status", &sidecar.FileEditorCall{SessionId: sessionId})
		if err != nil {
			return "", err
		}
		if answer.Editor == nil || answer.Editor.SessionId != sessionId {
			return "", errors.New("invalid editor status")
		}
		data, err := json.Marshal(answer.Editor)
		return string(data), err
	})
}

// Checkpoint text in the sealed draft without invoking Save.
func (self *SidecarFiles) Draft(sessionId, text string) error {
	return self.change("files.draft", sessionId, text, "draft")
}

// Drop the selected draft. Its restore window begins at the drop.
func (self *SidecarFiles) Discard(sessionId string) error {
	return self.change("files.discard", sessionId, "", "discarded")
}

// Release a session while preserving any unsaved draft.
func (self *SidecarFiles) Leave(sessionId string) error {
	return self.change("files.leave", sessionId, "", "closed")
}

// Notify only once the sidecar has accepted the change.
func (self *SidecarFiles) change(method, id, text, state string) error {
	_, err := traceWithReturnError(func() (string, error) {
		_, err := self.call(method, &sidecar.FileEditorCall{SessionId: id, Text: text})
		if err == nil {
			self.notify(id, state)
		}
		return "", err
	})
	return err
}

// Give only the authorized committed version to the platform picker.
// Report success only when the disclosure for that version is recorded.
func (self *SidecarFiles) Export(sessionId, action string) (string, error) {

	owner := self.owner
	owner.stateLock.Lock()
	host := owner.fileUi.host
	owner.stateLock.Unlock()
	return self.exportWithHost(sessionId, action, host)
}

// An editor can bind its own picker without replacing another active screen's.
func (self *SidecarFiles) exportWithHost(sessionId, action string, host SidecarFileHost) (string, error) {
	if host == nil {
		return "", sidecar.ErrFileExportCanceled
	}
	return self.exportWith(sessionId, action, func(packet *sidecar.FileExportData) (*sidecar.FileDestination, error) {
		data, err := json.Marshal(packet)
		if err != nil {
			return nil, err
		}
		pick := host.Export
		if action == "share" {
			pick = host.Share
		}
		reply, err := pick(string(data))
		if err != nil || reply == "" {
			return nil, err
		}
		destination := &sidecar.FileDestination{}
		if sidecarComputeDecode(reply, destination) != nil {
			// no picker was closed, and nobody can tell what became of the copy
			return &sidecar.FileDestination{}, nil
		}
		return destination, nil
	})
}

// Hands the copy to hand, which answers what became of it, nil where the person closed the picker. The record is told
// either way.
func (self *SidecarFiles) exportWith(sessionId, action string, hand func(packet *sidecar.FileExportData) (*sidecar.FileDestination, error)) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if action != "share" && action != "export" && action != "open" {
			return "", sidecar.ErrFileExportCanceled
		}
		answer, err := self.call("files.export", &sidecar.FileEditorCall{SessionId: sessionId, Choice: action})
		if err != nil {
			return "", err
		}
		packet := answer.Export
		if packet == nil || packet.Ticket == "" || packet.Warning != sidecar.FileExportWarning {
			return "", sidecar.ErrFileExportCanceled
		}
		report := &sidecar.FileEditorCall{SessionId: sessionId, Ticket: packet.Ticket}
		packet.Ticket = ""
		destination, err := hand(packet)
		closed := err == nil && destination == nil
		if err == nil && destination != nil && destination.Kind != "" {
			report.Destination = destination
		}
		answer, err = self.call("files.disclose", report)
		if closed {
			return "", errFilePickerClosed
		}
		if err != nil {
			return "", err
		}
		if answer.Destination == nil || report.Destination == nil {
			return "", sidecar.ErrFileExportCanceled
		}
		self.notify(sessionId, "exported")
		data, err := json.Marshal(answer.Destination)
		return string(data), err
	})
}
