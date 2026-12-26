//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agent_settings_source_page.go -- Settings > Agents over the core of ur.io's page Worker. A page can't watch a
// folder of the person's computer, so it has none.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The part of the page's harness that this reads and changes.
type sidecarAgentSettingsPageThreads interface {
	ThreadReview(ctx context.Context) (*sidecar.ThreadReview, error)
	SetThreadWeekly(weekly *sidecar.ThreadWeekly, act sidecar.SidecarActOrigin) error
	SettleThreadFinishes(ctx context.Context) error
	ThreadFinishPolicies() ([]sidecar.ThreadFinishPolicy, error)
	RevokeThreadFinish(policy sidecar.ThreadFinishPolicy, origin sidecar.SidecarActOrigin) error
}

// Bound to the network the Sidecar was enrolled in when the page opened.
type sidecarAgentSettingsPageSource struct {
	*sidecarNetworkMember
	saveArgs func() *sidecar.MemberHarnessConfigUpdateArgs
	// where there is no harness, an error that says where the reads stand
	threads func() (sidecarAgentSettingsPageThreads, error)
	watch   func(changed func(review *sidecar.ThreadReview)) Sub
}

func newSidecarAgentSettingsSource(owner *Sidecar, api *Api) sidecarAgentSettingsSource {
	return &sidecarAgentSettingsPageSource{
		sidecarNetworkMember: newSidecarNetworkMember(owner, api),
		saveArgs:             owner.harnessSaveArgs,
		threads: func() (sidecarAgentSettingsPageThreads, error) {
			page, err := sidecarPageHarnessOf(owner)
			if err != nil {
				return nil, err
			}
			return page.harness, nil
		},
		watch: newSidecarLeftOpenThreads(owner).watch,
	}
}

var errSidecarAgentSettingsNotHere = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarAgentSettingsPageSource) defaults(ctx context.Context) (*sidecarAgentDefaults, error) {
	if self.core == nil {
		return nil, errSidecarAgentSettingsNotHere
	}
	held, err := self.core.HarnessInstructions(ctx)
	if err != nil {
		return nil, sidecarHarnessMemoryError(err)
	}
	word, err := json.Marshal(held)
	if err != nil {
		return nil, err
	}
	return sidecarAgentDefaultsOf(string(word))
}

func (self *sidecarAgentSettingsPageSource) setParallel(ctx context.Context, vault string, before sidecarAgentParallel, next sidecarAgentParallel) error {
	return self.set(vault, func(vaultId sidecar.Id) error {
		return self.core.SetHarnessParallelDefaults(ctx, self.saveArgs(), vaultId, before.core(), next.core())
	})
}

func (self *sidecarAgentSettingsPageSource) setDeadlines(ctx context.Context, vault string, before sidecarAgentDeadlines, next sidecarAgentDeadlines) error {
	return self.set(vault, func(vaultId sidecar.Id) error {
		return self.core.SetHarnessDeadlineDefaults(ctx, self.saveArgs(), vaultId, before.core(), next.core())
	})
}

func (self *sidecarAgentSettingsPageSource) set(vault string, save func(vaultId sidecar.Id) error) error {
	if self.core == nil {
		return errSidecarAgentSettingsNotHere
	}
	vaultId, err := sidecar.ParseId(vault)
	if err != nil {
		return err
	}
	if err = save(vaultId); errors.Is(err, sidecar.ErrHarnessInstructionsChanged) || errors.Is(err, sidecar.ErrHarnessConfigConflict) {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	return err
}

// The weekly digest is this browser's own setting. The page isn't woken for it: it is told of at its time while the page
// is open, else once when it is next opened (sidecar's thread_digest.go).
func (self *sidecarAgentSettingsPageSource) digest(ctx context.Context) (*sidecarAgentDigest, error) {
	threads, err := self.threads()
	if err != nil {
		return nil, err
	}
	review, err := threads.ThreadReview(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarAgentDigestOfWeekly(review.Weekly)
}

func (self *sidecarAgentSettingsPageSource) setDigest(ctx context.Context, before sidecarAgentDigest, next sidecarAgentDigest) error {
	if now, err := self.digest(ctx); err != nil {
		return err
	} else if *now != before {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	threads, err := self.threads()
	if err != nil {
		return err
	}
	return threads.SetThreadWeekly(next.weekly(), sidecar.SidecarActConfirmed)
}

// The approvals that were given on this browser, without those that ended on another device.
func (self *sidecarAgentSettingsPageSource) approvals(ctx context.Context) ([]sidecarAgentApproval, error) {
	threads, err := self.threads()
	if err != nil {
		return nil, err
	}
	if err := threads.SettleThreadFinishes(ctx); err != nil {
		return nil, err
	}
	policies, err := threads.ThreadFinishPolicies()
	if err != nil {
		return nil, err
	}
	return sidecarAgentApprovalsOfPolicies(policies)
}

// Takes back the exact one that was shown. It only takes away, so it needs no passkey; giving one is an approval of its
// own, which does.
func (self *sidecarAgentSettingsPageSource) revoke(ctx context.Context, approval sidecarAgentApproval) error {
	now, err := self.approvals(ctx)
	if err != nil {
		return err
	}
	if !approval.standing || !slices.Contains(now, approval) {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	threads, err := self.threads()
	if err != nil {
		return err
	}
	if err = threads.RevokeThreadFinish(*approval.policy(), sidecar.SidecarActConfirmed); errors.Is(err, sidecar.ErrThreadReviewChanged) {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	return err
}

func (self *sidecarAgentSettingsPageSource) folders(ctx context.Context) ([]sidecarAgentFolder, error) {
	return nil, errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) addFolder(ctx context.Context, before []string, path string) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) removeFolder(ctx context.Context, before []string, path string) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) listen(told func(digest *sidecarAgentDigest, err error)) Sub {
	return self.watch(func(review *sidecar.ThreadReview) {
		if review != nil {
			told(sidecarAgentDigestOfWeekly(review.Weekly))
			return
		}
		if _, err := self.threads(); err != nil {
			told(nil, err)
			return
		}
		told(nil, errSidecarThreadsUnavailable)
	})
}
