//go:build !ios_extension && !js

// The compute terms for the apps (DESIGN-COMPUTE §15.3, §15.4, §21.9; BAL-M13-03): Compute()'s Terms and AcceptTerms,
// over the local core's ComputeClient in process, or, on the remote backend, over ur daemon's compute.terms methods
// (the root's compute_daemon_terms.go), so a desktop app shows what its daemon reads and both answer the same JSON.
//
//	Terms()              the compute settings' web search clause state, JSON: the compute terms' version, the clause
//	                     published now with its whole text (none while unpublished, when no search runs), every clause
//	                     the network accepted with the member who accepted it and when, whether this person may accept,
//	                     and whether the network accepted the clause, and the version published now; remote:
//	                     compute.terms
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
	"strconv"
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
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.remoteJson(remote, sidecarControlMethodComputeTerms, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
		}
		return sidecarComputeJson(client.Terms(self.ctx()))
	})
}

// Accepts the web search clause at version, the decimal version Terms answered, for the network (see the file header):
// the person's own act in the app's compute settings, after the app showed the clause's whole text.
func (self *SidecarCompute) AcceptTerms(versionText string) error {
	return traceWithError(func() error {
		version, err := strconv.ParseInt(versionText, 10, 64)
		if err != nil || version <= 0 || strconv.FormatInt(version, 10) != versionText {
			return errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			// the Confirm method, sent confirmed: the person accepted in the app's UI
			answer, err := self.remoteJson(remote, sidecarControlMethodComputeTermsAccept, &sidecarControlComputeTermsAcceptParams{
				Network: sidecarSupportNetwork(remote), Version: version,
			}, true)
			if err != nil {
				return err
			}
			if refusal := sidecarComputeRemoteRefusal(answer); refusal != nil {
				return &sidecarComputeRefusalError{code: refusal.Code}
			}
			return nil
		}
		_, err = client.AcceptTerms(self.ctx(), version)
		if refusal := sidecarComputeRefusalOf(err); refusal != nil {
			return &sidecarComputeRefusalError{code: refusal.Refusal.Code}
		}
		return err
	})
}
