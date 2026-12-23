//go:build !ios_extension && js && sidecar_page

package sdk

// The attached runs where the build has no device to reach a session from.

import (
	"context"
)

type sidecarAttachedNoSource struct{}

func newSidecarAttachedSource(owner *Sidecar) sidecarAttachedSource {
	return sidecarAttachedNoSource{}
}

var errSidecarAttachedNoSource = &sidecarReadError{state: SidecarReadUnavailable}

func (self sidecarAttachedNoSource) watch(changed func()) Sub {
	return newSub(func() {})
}

func (self sidecarAttachedNoSource) runs(ctx context.Context) ([]*sidecarAttachedRunRead, error) {
	return nil, errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) offers(ctx context.Context) ([]*sidecarAttachedOffer, error) {
	return nil, errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return nil, errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) start(ctx context.Context, start *sidecarAttachedStart) (string, error) {
	return "", errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) answer(ctx context.Context, runId string, promptId string, allow bool) error {
	return errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) steer(ctx context.Context, runId string, text string) error {
	return errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) switchTo(ctx context.Context, runId string, whenBusy string) error {
	return errSidecarAttachedNoSource
}

func (self sidecarAttachedNoSource) stop(ctx context.Context, runId string) error {
	return errSidecarAttachedNoSource
}
