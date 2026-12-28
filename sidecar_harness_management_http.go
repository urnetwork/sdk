//go:build !ios_extension && !js && sidecar_http

// The HTTP leg has no verified management transport.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// No host, local route or callback can be kept on this leg.
type sidecarManagedHarnesses struct{}

// Retain the ordinary HTTP text path.
func (self *SidecarHarness) sendManaged(id, mode, text string) (bool, error) { return false, nil }

// Retain the ordinary HTTP path of an act on a run.
func (self *SidecarHarness) runActManaged(agentId string, act string, ofId string) (bool, *sidecar.HarnessRunActReply, error) {
	return false, nil, nil
}

// No other device's run is open on this leg.
func (self *SidecarHarness) managedAct(id, operation string, params, reading any) (bool, error) {
	return false, nil
}

// Retain the ordinary HTTP UI path.
func (self *SidecarHarness) respondManaged(response *sidecar.HarnessUiResponse) (bool, error) {
	return false, nil
}

// There is no authenticated roster on this leg.
func (self *SidecarHarness) Harnesses(optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}

// No native session is available.
func (self *SidecarHarness) Attach(harness string, sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}

// Joining requires a verified session transport.
func (self *SidecarHarness) Join(harness string, sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}

// No device is opened on this leg, in nobody's name.
type sidecarHarnessMember struct {
	id      sidecar.Id
	current func() bool
}

func (self *SidecarHarness) joinFor(ctx context.Context, member *sidecarHarnessMember, harness string, sessionId string) (string, error) {
	return self.Join(harness, sessionId)
}

// See Attach.
func (self *SidecarHarness) AttachForMember(expectedMemberId string, harness string, sessionId string) (string, error) {
	return self.Attach(harness, sessionId)
}

// See Manage.
func (self *SidecarHarness) ManageForMember(expectedMemberId string, harness string) error {
	return self.Manage(harness)
}

// A native management channel is required.
func (self *SidecarHarness) Manage(harness string) error {
	return traceWithError(func() error { return ErrSidecarComputeNotBuilt })
}

// Decline before parsing any agent details.
func (self *SidecarHarness) Launch(harness string, specJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}

// No other host's models can be read on this leg.
func (self *SidecarHarness) RemoteModels(harness string, optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}

// No native subscription is available.
func (self *SidecarHarness) Watch(harness string, optionsJson string) error {
	return traceWithError(func() error { return ErrSidecarComputeNotBuilt })
}

// This leg owns no views to release.
func (self *SidecarHarness) Unmanage(harness string) { trace(func() {}) }

// No managed id can be registered on this leg.
func (self *SidecarHarness) managedId(agent string) bool { return false }

// Without a management link every question is this device's own.
func (self *SidecarHarness) managedQuestions(agentId, runId sidecar.Id, response *sidecar.HarnessQuestionResponse) ([]*sidecar.HarnessQuestionRequest, bool, error) {
	return nil, false, nil
}

// The HTTP client has no enrolled device key or control channel.
func (self *SidecarHarness) PreviewRemoteKey() (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}

// The HTTP client cannot register a local SSH key.
func (self *SidecarHarness) RegisterRemoteKey(reference string, confirmed bool) error {
	return traceWithError(func() error { return ErrSidecarComputeNotBuilt })
}

// The HTTP client asks no other member: only an enrolled device can.
func (self *SidecarHarness) RequestManagement(device string, expiresMillis int64) (string, error) {
	return traceWithReturnError(func() (string, error) { return "", ErrSidecarComputeNotBuilt })
}
