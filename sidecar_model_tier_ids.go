//go:build !ios_extension

package sdk

// sidecar_model_tier_ids.go -- the ids of the privacy tiers, and the tier of a
// company, for the rows of the screens that show a company and no model: a
// provider, a plan, a key of the person's own, an open harness, the seller of an
// enclave. It is the tier that the core's page of the tiers has the company in,
// found by the company's disclosure, and nothing here works one out.

import (
	"context"
	"errors"
)

// A privacy tier (the TierId of every row that has one), in the order shown. A row
// whose TierId is "" is one that the core, or an older daemon, says no tier of: it
// shows no pill, and an app works none out. Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarModelTierEnterprise = "enterprise"
	SidecarModelTierLight      = "light"
	SidecarModelTierNotPrivate = "not_private"
)

// Where the page of the tiers has a company.
type sidecarModelTierOfCompany struct {
	// a SidecarModelTier* value
	tierId string
	// the tier is off, by the person or the network, so nothing of it is used
	off bool
}

// The companies of the page by the ids of their disclosures. Nil has none, and the
// rows show no pill.
type sidecarModelTierIds map[string]sidecarModelTierOfCompany

// The families of the companies' disclosures, as the core names them.
const (
	sidecarModelTierFamilyProvider = "inference"
	sidecarModelTierFamilyPlan     = "plan"
	sidecarModelTierFamilyHarness  = "harness"
	sidecarModelTierFamilyEnclave  = "enclave"
	sidecarModelTierFamilySearch   = "search"

	// the person's own provider keys, one for all of them
	sidecarModelTierKeys = "key:custom"
)

// The tier of a company by its own name in a family, "" where the page doesn't
// have it.
func (self sidecarModelTierIds) of(family string, name string) string {
	return self[family+":"+name].tierId
}

// Whether the tier of a company is off.
func (self sidecarModelTierIds) isOff(family string, name string) bool {
	return self[family+":"+name].off
}

// What a screen's source needs for an act that waits for the page.
type sidecarModelTiersNeed interface {
	// errSidecarModelTiersNeeded where the act has to wait, before anything of it is
	// sent
	askModelTiers(ctx context.Context) error
	// comes back once the page is accepted
	waitModelTiers(ctx context.Context) (bool, error)
}

// An act needs the page of the tiers first, which is not accepted yet.
var errSidecarModelTiersNeeded = errors.New("models: the page of the privacy tiers is not accepted yet")
