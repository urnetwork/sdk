//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_run_requests_connect_js.go -- the person's answer to an agent of ur.io's page that asked for a service. The
// agent runs in the core of the page's Worker, which holds its request.

import (
	"bytes"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// SidecarConnections.Answer, for the page.
func (self *Sidecar) answerConnectionRequest(requestId string, answerJson string) error {
	answer := &sidecar.ConnectionRequestAnswer{}
	decoder := json.NewDecoder(bytes.NewReader([]byte(answerJson)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(answer); err != nil || requestId == "" {
		return sidecar.ErrConnectionRequestAnswer
	}
	core, _ := self.viewBackends()
	if core == nil {
		return errSidecarViewUnavailable
	}
	component, err := core.ServiceComponent()
	if err != nil {
		return err
	}
	return component.AnswerConnectionRequest(self.ctx, sidecar.SidecarActConfirmed, requestId, answer)
}
