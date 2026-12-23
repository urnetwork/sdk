//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
)

// An older call's one answer, for a source that waits for it: made with room for
// one, it is the call's callback.
type sidecarViewAnswers chan sidecarViewAnswer

type sidecarViewAnswer struct {
	result *SidecarResult
	err    error
}

// See SidecarResultCallback.
func (self sidecarViewAnswers) Result(result *SidecarResult, err error) {
	if err == nil && result == nil {
		err = errors.New("the call answered nothing")
	}
	select {
	case self <- sidecarViewAnswer{result: result, err: err}:
	default:
	}
}

func (self sidecarViewAnswers) wait(ctx context.Context) (*SidecarResult, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case answer := <-self:
		return answer.result, answer.err
	}
}
