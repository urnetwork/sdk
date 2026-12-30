//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agent_approvals_source_page.go -- what the member's agents ask, from the core of ur.io's page Worker. This
// source only reads: the page decides through the Worker's own call (approval_decide), by the same approval id, since a
// browser's decision takes a confirmation that the Worker gave and, for this page's own requests, the person's passkey.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/urnetwork/sidecar"
)

// How often the requests are read again for what nothing tells of, such as one that expired. As in the apps.
const sidecarPageApprovalsRefreshInterval = 60 * time.Second

// See sidecarAgentApprovalsSource.
type sidecarAgentApprovalsPageSource struct {
	owner *Sidecar
}

// What the member's agents ask this device to approve. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentApprovalsViewController(api *Api) *SidecarAgentApprovalsViewController {
	return newSidecarAgentApprovalsViewController(self.ctx, &sidecarAgentApprovalsPageSource{owner: self}, newSidecarViewMember(self, api),
		defaultSidecarAgentApprovalsSettings())
}

// See sidecarAgentApprovalsSource. The Worker's own call keeps the logs followed while the page waits on it.
func (self *sidecarAgentApprovalsPageSource) follow(ctx context.Context, changed func()) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return
	}
	context.AfterFunc(ctx, core.AddEventCallback(func(event sidecar.SidecarEvent) {
		switch event.Kind {
		case sidecar.SidecarEventState, sidecar.SidecarEventApprovalPending, sidecar.SidecarEventComputePolicyChanged:
			if ctx.Err() == nil {
				changed()
			}
		}
	}))
	go func() {
		ticker := time.NewTicker(sidecarPageApprovalsRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				changed()
			}
		}
	}()
}

// See sidecarAgentApprovalsSource. A browser that was let in to read alone is asked nothing.
func (self *sidecarAgentApprovalsPageSource) pending(ctx context.Context) ([]*sidecarAgentApprovalCard, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	approver, err := core.ApprovalApprover()
	if err != nil {
		return nil, err
	}
	requests, err := approver.ForHost(sidecar.ApprovalHostAppLocal).Pending(ctx)
	if errors.Is(err, sidecar.ErrRecordNotReader) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	memberDevices, _ := core.Devices()
	devices := sidecarDevicesOf(memberDevices)
	names := map[sidecar.Id]string{}
	for _, device := range memberDevices {
		names[device.SidecarId] = sidecarShownText(device.Name)
	}
	cards := []*sidecarAgentApprovalCard{}
	keyCounts := map[string]int{}
	for _, request := range requests {
		if request == nil || request.TeamAgent != nil {
			// a teammate's request for a session is Pending approvals', as in the apps
			continue
		}
		card := sidecarPageAgentApprovalCardOf(request, names)
		if request.Render != nil {
			card.answerDevices = sidecarAnswerDevicesOf(devices, newId([16]byte(request.Render.RequesterSidecarId)))
		}
		keyCounts[card.row.Key] += 1
		if keyCount := keyCounts[card.row.Key]; 1 < keyCount {
			card.row.Key += ":" + strconv.Itoa(keyCount)
			card.detail.Key = card.row.Key
		}
		cards = append(cards, card)
	}
	return cards, nil
}

// The request as its card, which offers no decision. A calendar's events are in its text.
func sidecarPageAgentApprovalCardOf(request *sidecar.SidecarRequestItem, names map[sidecar.Id]string) *sidecarAgentApprovalCard {
	idText := func(id sidecar.Id) string {
		if id == (sidecar.Id{}) {
			return ""
		}
		return id.String()
	}
	detail := SidecarApprovalDetail{
		KindId:        SidecarApprovalKindRequest,
		RefusedText:   sidecarShownText(request.Refused),
		Fields:        NewSidecarApprovalFieldList(),
		SupportFields: NewSidecarApprovalFieldList(),
		Reasons:       NewSidecarApprovalNoteList(),
		Warnings:      NewSidecarApprovalNoteList(),
		Meanings:      NewSidecarApprovalNoteList(),
		Flags:         NewStringList(),
		Events:        NewSidecarApprovalEventList(),
		Workers:       NewSidecarApprovalWorkerList(),
	}
	card := &sidecarAgentApprovalCard{sidecarApprovalCard: &sidecarApprovalCard{requestSha256: request.RequestSha256}}
	if render := request.Render; render != nil {
		detail.ActionId = render.KindName
		detail.ApprovalId = idText(request.ApprovalId)
		detail.DeviceName = names[render.RequesterSidecarId]
		detail.DeviceId = idText(render.RequesterSidecarId)
		detail.Text = sidecarShownText(render.Text())
		detail.UseCount = int64(render.Uses)
		detail.Template = render.Template
		detail.Retired = request.Retired
		card.agentId = idText(render.AgentId)
		card.runId = idText(render.RunId)
		card.tainted = render.Tainted
		if request.Delivery != nil {
			card.reviewRunId = card.runId
			if delivery, err := json.Marshal(request.Delivery); err == nil {
				card.review = newSidecarDeliveryCard(newSidecarJsonObject(delivery))
			}
		}
	}
	detail.addPage(sidecarPageApprovalPageOf(request), names, request.Refused != "")
	detail.showFiles(sidecarApprovalFilesOf(request.Files))
	detail.showUnsent(request.AnswerUnsent)
	// one that this device shows refused has no id
	detail.Key = detail.KindId + ":" + detail.ApprovalId
	card.detail = detail
	card.row = detail.row()
	return card
}

// See sidecarAgentApprovalsStopsAsking.
func (self *sidecarAgentApprovalsPageSource) stopAskingAway(ctx context.Context, card *sidecarAgentApprovalCard) error {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return errSidecarThreadUnavailable
	}
	if card.detail.DeviceId == core.Identity().SidecarId.String() {
		// a run of this browser's own
		approvalId, err := sidecar.ParseId(card.detail.ApprovalId)
		if err != nil {
			return err
		}
		harness, err := core.Harness()
		if err != nil {
			return err
		}
		return harness.StopAskingAwayShown(ctx, approvalId)
	}
	caller, err := self.owner.harnessCaller(newSidecarViewMember(self.owner, nil))
	if err != nil {
		return err
	}
	return caller.stopAskingAway(ctx, card)
}

// See sidecarAgentApprovalsSource.
func (self *sidecarAgentApprovalsPageSource) decide(ctx context.Context, card *sidecarAgentApprovalCard, decision string) (sidecarApprovalAnswer, error) {
	return sidecarApprovalAnswer{}, &sidecarReadError{state: SidecarReadUnavailable}
}
