//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Every screen whose act takes the browser's own key says why nothing was saved: there is no key yet, or the person
// didn't confirm. Neither reads as a failure of the save.
func TestSidecarSaveKeyReasonReachesEveryScreen(t *testing.T) {
	refused := errors.New("the person closed the window")
	for want, err := range map[string]error{
		SidecarSaveNoKey:        fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner),
		SidecarSaveNotConfirmed: fmt.Errorf("a program: %w", fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, refused)),
	} {
		connect.AssertEqual(t, sidecarSaveKeyReason(err), want)
		// a mentor, a reviewer, an import, trust, and a template got or changed
		connect.AssertEqual(t, sidecarReviewProblem(err, SidecarReviewProblemActFailed), want)
		connect.AssertEqual(t, sidecarModelErrorOf(err), want)
		connect.AssertEqual(t, sidecarDisclosuresNoticeOf(err), want)
	}
	connect.AssertEqual(t, sidecarSaveKeyReason(refused), "")
	connect.AssertEqual(t, sidecarReviewProblem(refused, SidecarReviewProblemActFailed), SidecarReviewProblemActFailed)
	connect.AssertEqual(t, sidecarModelErrorOf(refused), SidecarModelErrorFailed)
	connect.AssertEqual(t, sidecarDisclosuresNoticeOf(refused), SidecarDisclosuresNoticeCheck)
}
