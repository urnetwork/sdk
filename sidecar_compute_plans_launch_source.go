//go:build !ios_extension && !js

package sdk

// sidecar_compute_plans_launch_source.go -- T67 over the sidecar: the saved
// enclaves, the verified listing, connected clouds' prices, and a start's terms
// and approval (sidecar_enclaves.go, sidecar_cloud_connected.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

func (self *sidecarComputePlansCoreSource) enclaves(ctx context.Context) ([]sidecarComputeEnclave, error) {
	word, err := self.owner.Enclaves().List()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	summaries := []*sidecar.EnclaveSummary{}
	if err := json.Unmarshal([]byte(word), &summaries); err != nil {
		return nil, err
	}
	enclaves := []sidecarComputeEnclave{}
	for _, summary := range summaries {
		if summary != nil {
			enclaves = append(enclaves, sidecarComputeEnclave{
				enclaveId: summary.EnclaveId.String(), name: summary.Name, state: summary.State, incarnation: int64(summary.Incarnation),
				role: summary.Role, shape: summary.Shape, provider: summary.Provider, keeper: summary.Keeper != nil,
				tierId: sidecarModelTierIdOf(summary.Tier), tierOff: summary.TierOff,
			})
		}
	}
	return enclaves, nil
}

func (self *sidecarComputePlansCoreSource) indexerShape(ctx context.Context) (string, error) {
	shape, err := self.owner.Enclaves().IndexerShape()
	if sidecarComputeNoRoom(err) {
		// the clouds the person connected are compared for the same machine
		return sidecar.DefaultEnclaveIndexerShapeSettings().DefaultShapeId, nil
	}
	return shape, sidecarComputePlansReadError(err)
}

func (self *sidecarComputePlansCoreSource) machines(ctx context.Context) ([]sidecarComputeMachine, error) {
	word, err := self.owner.Enclaves().Machines()
	if sidecarComputeNoRoom(err) {
		return nil, errSidecarComputeNoRoom
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	shapes := []*sidecar.EnclaveShape{}
	if err := json.Unmarshal([]byte(word), &shapes); err != nil {
		return nil, err
	}
	machines := []sidecarComputeMachine{}
	for _, shape := range shapes {
		if shape != nil {
			machines = append(machines, sidecarComputeMachine{
				shape: shape.ShapeId, provider: shape.Provider, hourNanoUsd: shape.HourNanoUsd, label: shape.Label, regionClaim: shape.RegionClaim,
			})
		}
	}
	return machines, nil
}

func (self *sidecarComputePlansCoreSource) cloudsWait() bool {
	return self.core == nil
}

func (self *sidecarComputePlansCoreSource) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	kind := sidecar.CloudKindAgentsEnclave
	if role == sidecarComputeRoleIndexer {
		kind = sidecar.CloudKindIndexerEnclave
	}
	encoded, err := self.owner.CloudSetup().connectedEnclavePrices(sidecar.CloudPlanArgs{Kind: kind, Shape: shape})
	if err != nil {
		return nil
	}
	return sidecarComputeCloudOffersOf(encoded)
}

// Reads the priced rows. A row with anything more in it is not one this version
// can say all of, so none is shown.
func sidecarComputeCloudOffersOf(encoded []byte) []sidecarComputeCloudOffer {
	if len(encoded) == 0 {
		return nil
	}
	rows := []*sidecar.CloudEnclaveOffer{}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&rows) != nil {
		return nil
	}
	offers := []sidecarComputeCloudOffer{}
	for _, row := range rows {
		if row == nil {
			return nil
		}
		offers = append(offers, sidecarComputeCloudOffer{
			cloud: row.Cloud, regionClaim: row.Region, shape: row.Shape, label: string(row.Label), holder: row.Holder,
			disclosure: row.Disclosure, hourNanoUsd: int64(row.HourNanoUsd),
		})
	}
	return offers
}

func (self *sidecarComputePlansCoreSource) launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error) {
	reserve := spec.reserve
	request := &sidecar.EnclaveLaunchSpec{Name: spec.name, Shape: spec.shape, Provider: spec.provider, Role: spec.role, ReserveMonth: &reserve}
	if spec.startId != "" {
		startId, err := sidecar.ParseId(spec.startId)
		if err != nil {
			return nil, err
		}
		request.StartId = startId
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	word, err := self.owner.Enclaves().LaunchPlan(string(encoded))
	if errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	}
	if refused := sidecarComputeTierRefusal(err); refused != nil {
		return nil, refused
	}
	if err != nil {
		return nil, sidecarComputePlansActError(err, false)
	}
	return sidecarComputeLaunchPlanOf(word)
}

// Whether the core rents this network no cloud computer, since the network keeps its
// own log.
func sidecarComputeNoRoom(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrEnclaveOwnStorage) || errors.As(err, &refusal) && refusal.Reason == sidecar.DaemonReasonOwnStorage
}

// The core's refusal of an enclave by its privacy tier: the page is to be accepted
// first, or the tier is off. Nil for any other error.
func sidecarComputeTierRefusal(err error) error {
	switch {
	case sidecarNeedsModelTiers(err):
		return errSidecarModelTiersNeeded
	case sidecarModelTierOffRefused(err):
		return &sidecarComputeActError{id: SidecarComputeErrorTierOff, refused: true}
	}
	return nil
}

// The plan with the device's whole answer beside its terms: the answer as it
// came is what starts it.
func sidecarComputeLaunchPlanOf(word string) (*sidecarComputeLaunchPlan, error) {
	answer := &sidecarEnclaveLaunch{}
	if err := json.Unmarshal([]byte(word), answer); err != nil {
		return nil, err
	}
	review := answer.Review
	if review == nil {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	}
	return &sidecarComputeLaunchPlan{
		restart: answer.Spec.StartId != (sidecar.Id{}),
		origin:  word,
		terms: &sidecarComputeLaunchTerms{
			enclaveId: review.EnclaveId.String(), name: review.Name, incarnation: int64(review.Incarnation), shape: review.Shape,
			role: review.Role, provider: review.Provider, label: review.Label, regionClaim: review.RegionClaim, egress: review.Egress,
			keeper: review.Keeper, hourNanoUsd: review.HourNanoUsd, reserveMonth: review.ReserveMonth,
			reserveNanoUsd: int64(review.ReserveNanoUsd), disclosureVersion: int64(review.DisclosureVersion), needsDisclosure: review.NeedsDisclosure,
		},
	}, nil
}

func (self *sidecarComputePlansCoreSource) launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error {
	word, _ := plan.origin.(string)
	enclaves := self.owner.Enclaves()
	var err error
	if plan.restart {
		_, err = enclaves.Start(word)
	} else {
		_, err = enclaves.Create(word)
	}
	if self.core != nil && errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		// this device checked the terms again before it did anything. A daemon's
		// answer can be of a start that ran
		return &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	}
	if refused := sidecarComputeTierRefusal(err); refused != nil {
		return refused
	}
	// with no approval to ask for, nothing was started
	return sidecarComputePlansActError(err, !errors.Is(err, sidecar.ErrSidecarGateDenied))
}
