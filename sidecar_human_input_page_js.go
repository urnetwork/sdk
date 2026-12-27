//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_human_input_page_js.go -- the private dialog (T42) of ur.io's page Worker.
// The key origin's own sheet draws it over the page and has what is typed, which the
// page never gets; the browser's passkey, on a press of its own in the page after it,
// lets it go (D-UI-78).

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The private requests of one page Worker's agents, for its host to ask with and for
// the screens' Sidecars to show. Safe for concurrent use.
type SidecarPageInputs struct {
	dialogs *sidecarInputDialogs
}

// check answers the browser's own key for one request until ctx ends, nil where it has
// none by then.
func NewSidecarPageInputs(ctx context.Context, check func(ctx context.Context) sidecar.SidecarPresenceCheck) *SidecarPageInputs {
	timeout := sidecar.DefaultHumanInputSettings().PromptTimeout
	return &SidecarPageInputs{dialogs: newSidecarInputDialogsOf(ctx, func(message []byte) (*bridge.WebAuthnEvidence, error) {
		// as long as the person had to type: the core refuses a proof that comes after
		// the request's own end
		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		current := check(checkCtx)
		if current == nil {
			return nil, errSidecarPresenceNoSigner
		}
		return current(message)
	})}
}

// See sidecar.HumanInputProvider.
func (self *SidecarPageInputs) HumanInputFor(owner *sidecar.Sidecar) *sidecar.HumanInput {
	return self.dialogs.inputFor(owner)
}

// Gives the screens the Worker's private requests. Set it before the first of them
// opens.
func (self *Sidecar) SetPageInputs(inputs *SidecarPageInputs) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.inputs = inputs
}

// The requests of the Worker's agents, none where it was given no inputs.
func (self *Sidecar) OpenHumanInputViewController() *SidecarHumanInputViewController {
	inputs := func() *SidecarPageInputs {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.inputs
	}()
	if inputs == nil {
		return newSidecarHumanInputViewController(newSidecarInputDialogsOf(self.ctx, nil))
	}
	return newSidecarHumanInputViewController(inputs.dialogs)
}

// The whole snapshot, whatever version the page has.
func (self *SidecarHumanInputViewController) GetSnapshotSince(version int64) *SidecarHumanInputSnapshot {
	return self.GetSnapshot()
}

// Submits what was typed in the key origin's own sheet for the request of
// requestVersion: inputsJson lists {value, use} for each of its fields in their order,
// where use is "", "run" or "save", and a saved one has neither. False for a list that
// doesn't fit the request, which waits on. Whether it goes is said by the check after it.
func (self *SidecarHumanInputViewController) Enter(requestVersion int64, inputsJson string) bool {
	values := []struct {
		Value string `json:"value"`
		Use   string `json:"use"`
	}{}
	if json.Unmarshal([]byte(inputsJson), &values) != nil {
		return false
	}
	inputs := NewSidecarPrivateInputs()
	defer inputs.Close()
	for _, value := range values {
		if value.Use != "" && value.Use != sidecar.HumanInputUseRun && value.Use != sidecar.HumanInputSave ||
			inputs.Add([]byte(value.Value), value.Use == sidecar.HumanInputUseRun, value.Use == sidecar.HumanInputSave) != nil {
			return false
		}
	}
	return self.Submit(requestVersion, inputs) == nil
}
