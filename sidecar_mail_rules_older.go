//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_rules_older.go -- mail in a network that is older than mail's rules
// (sidecar DESIGN.md §15.8, DESIGN-COMPUTE.md §16.6; owner decision 1241): no
// rule gives anybody an address there, so Burner's home says that, and who
// changes it, in the place of Create your address and of turning mail on. An
// Owner or Admin turns the rules on, once for the network.

import (
	"context"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// What stands between the person and an address (SidecarMailRules.StateId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// the person is an Owner or Admin: TurnOnMailRules
	SidecarMailRulesTurnOn = "turn_on"
	// an Owner or Admin has to turn them on
	SidecarMailRulesAskAdmin = "ask_admin"
	// URnetwork's servers can't take the rules yet
	SidecarMailRulesWait = "wait"
	// they are on, and the network's own policy gives the person no address: an
	// Owner or Admin adds mail to it
	SidecarMailRulesPolicy = "policy"
)

// Why the last TurnOnMailRules did nothing (SidecarMailRules.ErrorId).
const (
	SidecarMailRulesErrorNone    = ""
	SidecarMailRulesErrorOffline = "offline"
	SidecarMailRulesErrorFailed  = "failed"
)

type SidecarMailRules struct {
	// a SidecarMailRules* value
	StateId string `json:"state_id"`
	// the person is an Owner or Admin
	IsAdmin bool `json:"is_admin"`
	// The button is offered. Not while TurningOn, nor offline
	CanTurnOn bool `json:"can_turn_on"`
	TurningOn bool `json:"turning_on"`
	// how many of the network's devices stop until they are updated, once the rules
	// are on, and whether there may be more
	PausingCount int  `json:"pausing_count"`
	PausingMore  bool `json:"pausing_more"`
	// a SidecarMailRulesError* value
	ErrorId string `json:"error_id"`
}

type sidecarDeskRules struct {
	on           bool
	isAdmin      bool
	mayTurnOn    bool
	wait         bool
	pausingCount int
	pausingMore  bool
}

func sidecarDeskRulesOf(status *sidecar.MailRulesStatus) *sidecarDeskRules {
	if status == nil {
		return nil
	}
	return &sidecarDeskRules{
		on: status.On, isAdmin: status.Admin, mayTurnOn: status.MayTurnOn, wait: status.ServicesLack,
		pausingCount: len(status.PausingSidecarIds), pausingMore: status.PausingMore,
	}
}

func (self *sidecarDeskRules) snapshot(turningOn bool, errorId string) *SidecarMailRules {
	rules := &SidecarMailRules{IsAdmin: self.isAdmin, TurningOn: turningOn, ErrorId: errorId}
	switch {
	case self.on:
		rules.StateId = SidecarMailRulesPolicy
	case self.wait:
		rules.StateId = SidecarMailRulesWait
	case self.isAdmin:
		rules.StateId = SidecarMailRulesTurnOn
		rules.CanTurnOn = self.mayTurnOn && !turningOn
		rules.PausingCount, rules.PausingMore = self.pausingCount, self.pausingMore
	default:
		rules.StateId = SidecarMailRulesAskAdmin
	}
	return rules
}

func sidecarMailRulesErrorOf(err error) string {
	switch {
	case err == nil:
		return SidecarMailRulesErrorNone
	case sidecarIsOffline(err):
		return SidecarMailRulesErrorOffline
	}
	return SidecarMailRulesErrorFailed
}

// A backend that turns mail's rules on: both of this sdk's do.
type sidecarMailRulesBackend interface {
	turnOnMailRules(ctx context.Context) error
}

var _ sidecarMailRulesBackend = (*sidecarMailCoreBackend)(nil)

// See sidecarMailRulesBackend.
func (self *sidecarMailCoreBackend) turnOnMailRules(ctx context.Context) error {
	if self.client == nil {
		return fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.TurnOnRules(ctx)
}

// See sidecarBurnerHomeSource: the person's act in the app, once.
func (self *sidecarMailOwnerSource) turnOnMailRules(ctx context.Context) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		backend, ok := mail.backend.(sidecarMailRulesBackend)
		if !ok {
			return false, errSidecarMailUnavailable
		}
		return true, backend.turnOnMailRules(ctx)
	})
	return err
}
