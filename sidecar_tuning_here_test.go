//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// An app that hosts its own Sidecar runs its tunings itself. A phone's pause while the person is out of the app, and a
// desktop app's go on: its window can be closed or behind others.
func TestSidecarTuningRunsInTheAppThatHostsItsSidecar(t *testing.T) {
	for hostClass, pauses := range map[string]bool{SidecarHostClassAndroid: true, SidecarHostClassIos: true, SidecarHostClassDesktop: false} {
		local, _ := openForegroundTestSdk(t, hostClass, false)
		if source := newSidecarTuningSource(local, nil); !source.runs() || source.pausesAway() != pauses || source.here != local.tuningHere() {
			t.Fatalf("%s runs %v, pauses %v", hostClass, source.runs(), source.pausesAway())
		}
	}
}

// The pages of such an app hear from its own tuner what a daemon would say, in a daemon's words where one refuses, and
// nothing runs once the Sidecar is closed.
func TestSidecarTuningAnswersFromTheAppItself(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	source := newSidecarTuningSource(local, nil)
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	told, ended := make(chan *tuning.StatusView, 1), make(chan struct{})
	watchCtx, stop := context.WithCancel(ctx)
	go func() {
		defer close(ended)
		source.watch(watchCtx, func(status *tuning.StatusView) {
			select {
			case told <- status:
			default:
			}
		})
	}()
	select {
	case status := <-told:
		if len(status.Tunings) != 0 {
			t.Errorf("a new device has %d tunings", len(status.Tunings))
		}
	case <-ctx.Done():
		t.Error("nothing was told")
	}
	stop()
	<-ended
	var refusal *sidecarControlError
	if err := source.act(ctx, tuning.MethodStop, &tuning.Params{Id: sidecar.NewId().String()}); !errors.As(err, &refusal) || refusal.Message == "" {
		t.Errorf("a tuning nobody has was stopped: %v", err)
	}
	if err := local.CloseAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	if closed := newSidecarTuningSource(local, nil); closed.runs() {
		t.Error("a closed Sidecar runs tunings")
	}
}

// Why a page's program isn't there is told apart: without a connection the person tries again, and a page from before the
// site's last release has to be loaded again.
func TestSidecarTuningFailureOfAPagesProgram(t *testing.T) {
	for reason, err := range map[string]error{
		SidecarTuningOffline: &sidecarReadError{offline: true, cause: tuning.ErrProgramOffline},
		SidecarTuningOldPage: &sidecarReadError{state: SidecarReadUnavailable, id: SidecarTuningOldPage, cause: tuning.ErrProgramOutdated},
		SidecarTuningFailed:  tuning.ErrProgramGone,
	} {
		if told, _ := sidecarTuningFailure(err); told != reason {
			t.Errorf("%v is told as %q, not %q", err, told, reason)
		}
	}
}
