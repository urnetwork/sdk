//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_holds_source.go -- what is on the devices of Account › Bridge, read
// from where their own screens read it: the harnesses (T2), the connected ones (T19),
// the Go apps, and the person's enclaves by their cards.

import (
	"cmp"
	"context"
	"errors"
	"math"
	"strings"

	"github.com/urnetwork/sidecar"
)

// See sidecarBridgeHoldsSource.
type sidecarBridgeHoldReads struct {
	*sidecarModelTiersOwner
	harnessSource  sidecarHarnessesSource
	attachedSource sidecarAttachedSource
	goAppsSource   sidecarGoAppsSource
	// this device, "" for a page, whose own harness is in no row
	deviceId func() string
	// whether this device can stop an enclave, and delete one
	stops bool
}

func newSidecarBridgeHoldReads(owner *Sidecar, api *Api, deviceId func() string, stops bool) *sidecarBridgeHoldReads {
	return &sidecarBridgeHoldReads{
		sidecarModelTiersOwner: &sidecarModelTiersOwner{owner: owner},
		harnessSource:          newSidecarHarnessesSource(owner, newSidecarViewMember(owner, api)),
		attachedSource:         newSidecarAttachedSource(owner),
		goAppsSource:           newSidecarGoAppsSource(owner, api),
		deviceId:               deviceId,
		stops:                  stops,
	}
}

// Whether err says that there is nothing to read here at all, such as a core with no
// harnesses, which is no harness and no failure.
func sidecarBridgeNothing(err error) bool {
	var readError *sidecarReadError
	return errors.As(err, &readError) && readError.state == SidecarReadUnavailable
}

// See sidecarBridgeHoldsSource. The device's own, and those of the person's other
// devices and enclaves.
func (self *sidecarBridgeHoldReads) harnesses(ctx context.Context) ([]sidecarBridgeHarness, error) {
	answer, err := self.harnessSource.list(ctx)
	if sidecarBridgeNothing(err) {
		answer, err = &sidecarHarnessesAnswer{}, nil
	}
	if err != nil {
		return nil, err
	}
	enclaveIds := map[string]string{}
	for _, row := range answer.rows {
		if row.Kind != SidecarHarnessEnclave {
			continue
		}
		// a row has its enclave's name, and the list has it by its id. An enclave whose
		// card can't be read has no row to be on
		if summaries, err := self.summaries(ctx); err == nil {
			enclaveIds = sidecarBridgeEnclaveIdsOf(summaries)
		}
		break
	}
	harnesses := sidecarBridgeHarnessesOf(answer.rows, enclaveIds)
	if deviceId := self.deviceId(); deviceId != "" {
		here, err := self.harnessSource.here(ctx)
		if err != nil && !sidecarBridgeNothing(err) {
			return nil, err
		}
		if err == nil && here.Status != SidecarHarnessNotOpen {
			harnesses = append(harnesses, sidecarBridgeHarness{
				deviceKey: deviceId, key: sidecarBridgeOwnHarness, statusId: here.Status, agentCount: here.AgentCount, openId: SidecarBridgeOpenAgents,
			})
		}
	}
	return harnesses, nil
}

// The key of a device's own harness among its harnesses.
const sidecarBridgeOwnHarness = "own"

// The ids of the enclaves by their names. A name that two have names neither.
func sidecarBridgeEnclaveIdsOf(summaries []*sidecar.EnclaveSummary) map[string]string {
	ids := map[string]string{}
	for _, summary := range summaries {
		if summary == nil {
			continue
		}
		if _, held := ids[summary.Name]; held {
			ids[summary.Name] = ""
			continue
		}
		ids[summary.Name] = summary.EnclaveId.String()
	}
	return ids
}

// The harnesses of the screen's rows, but one that nothing is known of.
func sidecarBridgeHarnessesOf(rows []*SidecarHarnessRow, enclaveIds map[string]string) []sidecarBridgeHarness {
	harnesses := []sidecarBridgeHarness{}
	for _, row := range rows {
		target, _ := strings.CutPrefix(row.Key, row.Kind+":")
		if row.Kind == SidecarHarnessEnclave {
			if target = enclaveIds[target]; target != "" {
				target = sidecarBridgeEnclaveKey(target)
			}
		}
		if target == "" || row.Status == SidecarHarnessUnknown {
			continue
		}
		agents := row.Agents.getAll()
		harness := sidecarBridgeHarness{
			deviceKey: target, key: sidecarBridgeOwnHarness, statusId: row.Status, agentCount: len(agents),
			openId: SidecarBridgeOpenAgents, harnessKey: row.Key,
		}
		for _, agent := range agents {
			if agent.Status == SidecarHarnessAgentWaiting {
				harness.statusId = SidecarBridgeHarnessWaiting
			}
		}
		if len(agents) == 1 && agents[0].RunId != "" {
			harness.openId, harness.agentId, harness.runId = SidecarBridgeOpenRun, agents[0].AgentId, agents[0].RunId
		}
		harnesses = append(harnesses, harness)
	}
	return harnesses
}

// See sidecarBridgeHoldsSource. A row for each open session of a connected harness.
func (self *sidecarBridgeHoldReads) attached(ctx context.Context) ([]sidecarBridgeHarness, error) {
	offers, err := self.attachedSource.offers(ctx)
	if sidecarBridgeNothing(err) {
		return nil, nil
	}
	if err != nil || len(offers) == 0 {
		return nil, err
	}
	runs, err := self.attachedSource.runs(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarBridgeAttachedOf(offers, runs), nil
}

func sidecarBridgeAttachedOf(offers []*sidecarAttachedOffer, runs []*sidecarAttachedRunRead) []sidecarBridgeHarness {
	harnesses := []sidecarBridgeHarness{}
	placeOf := map[string]int{}
	for _, offer := range offers {
		// a session has an offer for each of its models
		key := "attached:" + offer.binary + "/" + offer.session
		if place, held := placeOf[offer.deviceId+"/"+key]; held {
			harness := &harnesses[place]
			harness.usedMillis = max(harness.usedMillis, offer.updatedMillis)
			continue
		}
		harness := sidecarBridgeHarness{
			deviceKey: offer.deviceId, key: key, name: offer.harness, text: cmp.Or(offer.project, offer.session), tierId: offer.tierId,
			statusId: SidecarHarnessReady, openId: SidecarBridgeOpenAttachedRuns, usedMillis: offer.updatedMillis,
		}
		switch {
		case offer.closed:
			harness.statusId = SidecarHarnessNotAnswering
		case offer.busy:
			harness.statusId = SidecarHarnessWorking
		}
		current := 0
		for _, run := range runs {
			if run.session != offer.session || run.harness != offer.harness || run.device != offer.device {
				continue
			}
			switch run.state {
			case SidecarAttachedWaiting:
				harness.statusId = SidecarBridgeHarnessWaiting
			case SidecarAttachedWorking, SidecarAttachedQueued:
				if harness.statusId == SidecarHarnessReady {
					harness.statusId = SidecarHarnessWorking
				}
			default:
				continue
			}
			current += 1
			harness.attachedRunId = run.id
		}
		if current == 1 {
			harness.openId = SidecarBridgeOpenAttached
		} else {
			harness.attachedRunId = ""
		}
		placeOf[offer.deviceId+"/"+key] = len(harnesses)
		harnesses = append(harnesses, harness)
	}
	return harnesses
}

// See sidecarBridgeHoldsSource. The ones that run now, the newest first on each device.
func (self *sidecarBridgeHoldReads) goApps(ctx context.Context) ([]sidecarBridgeGoApp, error) {
	apps, err := self.goAppsSource.apps(ctx)
	if sidecarBridgeNothing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sidecarBridgeGoAppsOf(apps), nil
}

func sidecarBridgeGoAppsOf(apps []*sidecarGoApp) []sidecarBridgeGoApp {
	goApps := []sidecarBridgeGoApp{}
	for _, app := range apps {
		name := sidecarViewLine(app.name)
		if name == "" {
			continue
		}
		for _, run := range app.runs {
			if run.stateId != SidecarGoAppStateRunning && run.stateId != SidecarGoAppStateWaiting {
				continue
			}
			goApps = append(goApps, sidecarBridgeGoApp{deviceId: run.deviceId, name: name, usedMillis: run.startedAtMillis})
		}
	}
	return goApps
}

func (self *sidecarBridgeHoldReads) summaries(ctx context.Context) ([]*sidecar.EnclaveSummary, error) {
	if core, remote := self.owner.viewBackends(); core == nil && remote == nil {
		return nil, errSidecarViewUnavailable
	}
	return newSidecarEnclaves(self.owner.computeArgs()).summaries(ctx)
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeHoldReads) cards(ctx context.Context) ([]sidecarBridgeCard, error) {
	summaries, err := self.summaries(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarBridgeCardsOf(summaries, self.stops), nil
}

// Where an enclave is by the core's word for it. A word this version doesn't know is
// an enclave that nobody could ask, and one with "" here is in no list.
var sidecarBridgeEnclaveStates = map[string]string{
	"requested":   SidecarBridgeEnclaveStarting,
	"creating":    SidecarBridgeEnclaveStarting,
	"made":        SidecarBridgeEnclaveStarting,
	"attesting":   SidecarBridgeEnclaveStarting,
	"provisioned": SidecarBridgeEnclaveStarting,
	"joining":     SidecarBridgeEnclaveStarting,
	"running":     SidecarBridgeEnclaveRunning,
	"stopping":    SidecarBridgeEnclaveStopping,
	"stopped":     SidecarBridgeEnclaveStopped,
	"failed":      SidecarBridgeEnclaveFailed,
	"deleting":    "",
	"deleted":     "",
	"refused":     "",
}

// The cards of the person's enclaves. stops is whether this device can stop and
// delete one.
func sidecarBridgeCardsOf(summaries []*sidecar.EnclaveSummary, stops bool) []sidecarBridgeCard {
	cards := []sidecarBridgeCard{}
	for _, summary := range summaries {
		if summary == nil || summary.EnclaveId == (sidecar.Id{}) || math.MaxInt64 < summary.Incarnation {
			continue
		}
		stateId, known := sidecarBridgeEnclaveStates[summary.State]
		switch {
		case !known:
			stateId = SidecarBridgeEnclaveUnknown
		case stateId == "":
			continue
		}
		card := sidecarBridgeCard{
			id: summary.EnclaveId.String(), incarnation: int64(summary.Incarnation), name: summary.Name, stateId: stateId,
			stopCause: summary.StopCause, machine: summary.Shape, providerId: summary.Provider, tierId: sidecarModelTierIdOf(summary.Tier), tierOff: summary.TierOff,
			hourNanoUsd: max(summary.HourNanoUsd, 0), address: summary.Address, privateName: summary.PrivateName, forAgents: summary.Role == "agents",
		}
		if summary.SidecarId != nil {
			card.sidecarId = summary.SidecarId.String()
		}
		// the machine is there, so it is paid for. The core asks once more as it stops
		card.canStop = stops && card.sidecarId != "" && (stateId == SidecarBridgeEnclaveRunning || stateId == SidecarBridgeEnclaveStarting)
		// one on its way ends there first, and the network's mail has a page of its own
		card.canDelete = stops && !card.moves() && summary.Role == "agents"
		// the network's mail leaves by the network's own rule
		card.hasInternet = stops && stateId == SidecarBridgeEnclaveRunning && card.sidecarId != "" && summary.Role == "agents"
		if stateId == SidecarBridgeEnclaveRunning && summary.Unreachable {
			card.stateId = SidecarBridgeEnclaveUnknown
		}
		cards = append(cards, card)
	}
	return cards
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeHoldReads) watchHarnesses(changed func()) Sub {
	return self.harnessSource.watch(changed)
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeHoldReads) watchAttached(changed func()) Sub {
	return self.attachedSource.watch(changed)
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeHoldReads) watchGoApps(changed func()) Sub {
	return self.goAppsSource.follow(func(key string, logOnly bool) {
		if !logOnly {
			changed()
		}
	})
}
