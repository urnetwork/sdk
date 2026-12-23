//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The mentors of a page, which runs no agent of its own: unavailable.
type sidecarMentorNoSource struct{}

func newSidecarMentorSource(owner *Sidecar, api *Api) sidecarMentorSource {
	return sidecarMentorNoSource{}
}

func (self sidecarMentorNoSource) current() bool {
	return true
}

func (self sidecarMentorNoSource) agent(ctx context.Context, agentId string) (*sidecarMentorAgent, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarMentorNoSource) mentors(ctx context.Context) (*sidecar.HarnessMentors, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarMentorNoSource) picker(ctx context.Context, task string) (*sidecar.InferPicker, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarMentorNoSource) setMentor(ctx context.Context, agent string, model string, acknowledged bool) error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarMentorNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}
