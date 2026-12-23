//go:build !ios_extension && js && sidecar_page

package sdk

// The run's questions where the build has no harness.

import (
	"context"
)

type sidecarRunQuestionsNoSource struct{}

func newSidecarRunQuestionsSource(owner *Sidecar) sidecarRunQuestionsSource {
	return sidecarRunQuestionsNoSource{}
}

func (self sidecarRunQuestionsNoSource) read(ctx context.Context, agentId string) (*sidecarRunQuestionsRead, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarRunQuestionsNoSource) answer(ctx context.Context, agentId string, question *sidecarRunQuestionAsked, answers []sidecarRunQuestionAnswer) error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarRunQuestionsNoSource) watch(agentId string, watch *sidecarRunQuestionsWatch) Sub {
	return newSub(func() {})
}
