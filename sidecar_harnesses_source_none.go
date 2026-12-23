//go:build !ios_extension && js && sidecar_page

package sdk

// The harnesses where the build has no device to list them for.

import (
	"context"
)

type sidecarHarnessesNoSource struct{}

func newSidecarHarnessesSource(owner *Sidecar, member sidecarViewMember) sidecarHarnessesSource {
	return sidecarHarnessesNoSource{}
}

var errSidecarHarnessesNoSource = &sidecarReadError{state: SidecarReadUnavailable}

func (self sidecarHarnessesNoSource) here(ctx context.Context) (*SidecarHarnessHere, error) {
	return &SidecarHarnessHere{Status: SidecarHarnessNotOpen}, nil
}

func (self sidecarHarnessesNoSource) list(ctx context.Context) (*sidecarHarnessesAnswer, error) {
	return nil, errSidecarHarnessesNoSource
}

func (self sidecarHarnessesNoSource) watch(changed func()) Sub {
	return newSub(func() {})
}

func (self sidecarHarnessesNoSource) reviewKey(ctx context.Context) (*sidecarHarnessKeyReview, error) {
	return nil, errSidecarHarnessesNoSource
}
