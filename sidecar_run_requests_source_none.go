//go:build !ios_extension && js && sidecar_page

package sdk

// What a run waits for where no harness runs: the bot's harness is a device's, and this build has none to ask.

import (
	"context"
)

type sidecarRunRequestsNoSource struct{}

func newSidecarRunRequestsSource(owner *Sidecar) sidecarRunRequestsSource {
	return sidecarRunRequestsNoSource{}
}

var errSidecarRunRequestsNoSource = &sidecarReadError{state: SidecarReadUnavailable}

func (self sidecarRunRequestsNoSource) read(ctx context.Context, agentId string) (*sidecarRunRequestsRead, error) {
	return nil, errSidecarRunRequestsNoSource
}

func (self sidecarRunRequestsNoSource) watch(agentId string, watch *sidecarRunRequestsWatch) Sub {
	return newSub(func() {})
}

func (self sidecarRunRequestsNoSource) answer(ctx context.Context, id string, answer *sidecarRunRequestAnswer) error {
	return errSidecarRunRequestsNoSource
}

func (self sidecarRunRequestsNoSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return nil, errSidecarRunRequestsNoSource
}

func (self sidecarRunRequestsNoSource) acknowledge(ctx context.Context, shown *SidecarDisclosureText) error {
	return errSidecarRunRequestsNoSource
}

func (self sidecarRunRequestsNoSource) alwaysWaits(ctx context.Context) (map[string]bool, error) {
	return nil, errSidecarRunRequestsNoSource
}

func (self sidecarRunRequestsNoSource) setAlwaysWait(ctx context.Context, plan string, wait bool) error {
	return errSidecarRunRequestsNoSource
}
