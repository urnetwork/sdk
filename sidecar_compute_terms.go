//go:build !ios_extension && !js

// The compute terms for the apps (DESIGN-COMPUTE §15.3, §15.4, §21.9; BAL-M13-03): Compute()'s Terms and AcceptTerms,
// over the local core's ComputeClient in process, or, on the remote backend, over ur daemon's compute.terms methods
// (the root's compute_daemon_terms.go), so a desktop app shows what its daemon reads and both answer the same JSON.
//
//	Terms()              the compute settings' web search clause state, JSON: the compute terms' version, the clause
//	                     published now with its whole text (none while unpublished, when no search runs), every clause
//	                     the network accepted with the member who accepted it and when, whether this person may accept,
//	                     and whether the network accepted the clause, and the version published now; remote:
//	                     compute.terms. Where the owner's own sign-in alone accepts the clause and the app has it,
//	                     what api answers that sign-in
//	AcceptTerms(version) the web search clause accepted at version, the decimal form of the version Terms answered
//	                     (CSURF's signature for §15.3's AcceptTerms(version)), an Owner's or Admin's act in the app's
//	                     compute settings after the app showed the clause's whole text (§15.4); remote: the Confirm
//	                     method compute.terms.accept, sent confirmed. No Harness tool, MCP tool or run calls it
//
// A refusal api answered with a code reads, for Terms, as {"refusal": {"code", "retry_after_ms"}}, and for AcceptTerms
// as an error naming the code alone: role_required for a person who is no Owner or Admin, terms_changed where the
// clause changed since Terms answered it (read Terms again and show the new text), terms_unpublished while none is
// published. A screen binds these as one view controller: Terms for its state, read again after AcceptTerms, whose
// answer changes it; the terms change on no event of their own, so the screen reads them as it opens. Nothing here runs
// in the VPN extension. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/urnetwork/sidecar"
)

// The daemon's terms methods, as compute_daemon_terms.go names them; TestComputeTermsControlWireMatchesTheDaemon holds
// them to that source on the legs that build it.
const (
	sidecarControlMethodComputeTerms       = "compute.terms"
	sidecarControlMethodComputeTermsAccept = "compute.terms.accept"
)

// compute.terms.accept's params, the daemon's DaemonComputeTermsAcceptParams.
type sidecarControlComputeTermsAcceptParams struct {
	Network string `json:"network,omitempty"`
	Version int64  `json:"version"`
}

// The network's compute terms, JSON (see the file header).
func (self *SidecarCompute) Terms() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.terms(self.ctx())
	})
}

func (self *SidecarCompute) terms(ctx context.Context) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	word := ""
	if remote != nil {
		word, err = sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeTerms, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
	} else {
		word, err = sidecarComputeJson(client.Terms(ctx))
	}
	if err != nil {
		return word, err
	}
	var command *sidecar.AdminCommand
	var body json.RawMessage
	// the terms name no id the core would label, so api's answer to the person's sign-in is read here
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
		command, body, err = self.viewSignedIn(ctx, refusal, sidecar.ComputeTermsCommand)
	} else {
		command, body, err = self.termsSignedIn(ctx, word)
	}
	if err != nil {
		return sidecarComputeJson(nil, err)
	}
	if command == nil {
		return word, nil
	}
	return sidecarComputeJson(sidecar.ReadComputeTerms(body))
}

// The terms as the person's sign-in reads them, where word, the device's own read, says that it may not accept them. A
// network whose log is on its own devices lets each of those read the clause, and takes the owner's sign-in alone for its
// acceptance (DESIGN-COMPUTE 14.3). Nil where the device's answer stands.
func (self *SidecarCompute) termsSignedIn(ctx context.Context, word string) (*sidecar.AdminCommand, json.RawMessage, error) {
	device := struct {
		MayAccept bool `json:"may_accept"`
	}{}
	if json.Unmarshal([]byte(word), &device) != nil || device.MayAccept {
		return nil, nil, nil
	}
	if api := self.currentApi(); api == nil || !api.HasNetworkCredential() {
		return nil, nil, nil
	}
	_, plans, err := self.deviceTiers(ctx)
	if err != nil {
		// the device's read of the clause is right without them
		return nil, nil, nil
	}
	session := self.signInOf(plans)
	if session == nil {
		return nil, nil, nil
	}
	return self.viewWith(ctx, session, plans.NetworkId, sidecar.ComputeTermsCommand)
}

// Accepts the shown version as canonical positive decimal text. Call only after an Owner or Admin reads the whole
// clause and confirms in the app. A stale or unpublished version is refused without substituting the latest version.
func (self *SidecarCompute) AcceptTerms(version string) error {
	return traceWithError(func() error {
		termsVersion, err := strconv.ParseInt(version, 10, 64)
		if err != nil || termsVersion <= 0 || strconv.FormatInt(termsVersion, 10) != version {
			return errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote == nil {
			_, err := client.AcceptTerms(self.ctx(), termsVersion)
			if refusal := sidecarComputeRefusalOf(err); refusal != nil {
				err = self.acceptTermsSignedIn(self.ctx(), refusal.Refusal, termsVersion)
			}
			return sidecarComputeErrorOf(err)
		}
		params := &sidecarControlComputeTermsAcceptParams{Network: sidecarSupportNetwork(remote), Version: termsVersion}
		reply := &struct {
			sidecar.ComputeTerms
			sidecarComputeRefusalReply
		}{}
		if err := remote.call(self.ctx(), sidecarControlMethodComputeTermsAccept, params, true, reply); err != nil {
			return err
		}
		if reply.Refusal != nil {
			return sidecarComputeErrorOf(self.acceptTermsSignedIn(self.ctx(), reply.Refusal, termsVersion))
		}
		for _, receipt := range reply.Accepted {
			if receipt != nil && receipt.Clause == sidecar.ComputeTermsClauseWebSearch && receipt.Version >= termsVersion &&
				receipt.MemberId != (sidecar.Id{}) && !receipt.AcceptTime.IsZero() {
				return nil
			}
		}
		return fmt.Errorf("%w: no receipt for the submitted web search clause version", sidecar.ErrSidecarApiReply)
	})
}

// The acceptance api refused the device, made with the person's own sign-in where api takes that.
func (self *SidecarCompute) acceptTermsSignedIn(ctx context.Context, refusal *sidecarComputeRefusal, version int64) error {
	body, err := self.actSignedIn(ctx, refusal, "/compute/terms", map[string]any{"clause": sidecar.ComputeTermsClauseWebSearch, "version": version})
	if err != nil {
		return err
	}
	_, err = sidecar.ReadComputeAcceptedTerms(body, version)
	return err
}
