//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// That a person's storage is moving, or that their vault can't be used yet, comes before a code that says only that it
// failed. It comes after what the mail itself refuses, and is never said of a send that may have gone.
func TestMailCodesSayThatTheStorageIsMoving(t *testing.T) {
	moving := &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrEvsHolderOffline.Error(), Reason: SidecarStorageSwitching}
	for name, c := range map[string]struct {
		err     error
		want    string
		unknown bool
	}{
		"a daemon's word":              {fmt.Errorf("list: %w", moving), SidecarStorageSwitching, false},
		"a vault that isn't made":      {fmt.Errorf("list: %w", sidecar.ErrRecordVaultNotReady), sidecar.RecordVaultWaitingReason(sidecar.ErrRecordVaultNotReady), false},
		"a receiver that is away":      {sidecar.ErrEvsHolderOffline, sidecarMailCodeHolderOffline, false},
		"another device's mail":        {errors.Join(sidecar.ErrMailOnReceiver, moving), sidecarMailCodeOnReceiver, false},
		"a file that is gone":          {errors.Join(sidecar.ErrMailDraftFileAbsent, moving), sidecarMailCodeFiles, false},
		"a send that may have gone":    {errors.Join(sidecar.ErrMailSendUncertain, moving), sidecarMailCodeHolderOffline, true},
		"a change that may have stood": {errors.Join(sidecar.ErrMailConfigUncertain, sidecar.ErrRecordVaultNotReady), sidecarMailCodeRefused, true},
		"no answer":                    {errors.Join(context.DeadlineExceeded, moving), sidecarMailCodeUnavailable, true},
	} {
		if c.want == "" {
			t.Fatalf("%s: the core has no reason for it", name)
		}
		if code := sidecarMailCodeOf(c.err); code != c.want {
			t.Errorf("%s is %q, want %q", name, code, c.want)
		}
		var refusal *sidecarMailRefusal
		if !errors.As(sidecarMailRefusalOf(c.err), &refusal) || refusal.unknown != c.unknown {
			t.Errorf("%s: refused as %+v", name, refusal)
		}
		if id := sidecarMailErrorIdOf(refusal); c.unknown && id != c.want {
			t.Errorf("%s may have been done, and says %q", name, id)
		}
	}
}

// A refusal that a person can do something about has a code of its own: the network's policy, and mail that another
// device began. A message says of the first only that it was refused, as before.
func TestMailCodesNameWhatAPersonCanDo(t *testing.T) {
	for _, each := range []struct {
		err      error
		want     string
		messages string
	}{
		{sidecar.ErrMailConfigNoGrant, SidecarMailErrorNotAllowed, sidecarMailCodeRefused},
		{fmt.Errorf("%w: %w", sidecar.ErrMailConfigNoGrant, sidecar.ErrMailRemoteRefused), SidecarMailErrorNotAllowed, sidecarMailCodeRefused},
		{fmt.Errorf("%w: %w", sidecar.ErrMailBegunElsewhere, sidecar.ErrMailConfigUnseated), SidecarMailErrorBegunElsewhere, SidecarMailErrorBegunElsewhere},
		{sidecar.ErrMailConfigUnseated, sidecarMailCodeUnavailable, sidecarMailCodeUnavailable},
		{sidecar.ErrMailNotUnfinished, SidecarMailErrorRecordsChanged, SidecarMailErrorRecordsChanged},
	} {
		if code := sidecarMailCodeOf(fmt.Errorf("a synthetic call: %w", each.err)); code != each.want {
			t.Errorf("%v is %q, want %q", each.err, code, each.want)
		}
		if id := sidecarMailSendErrorIdOf(sidecarMailRefusalOf(each.err)); id != each.messages {
			t.Errorf("a message says %q of %v, want %q", id, each.err, each.messages)
		}
	}
}

// A part that a screen can't read says so too, though the rest of the read stands: the logins, and the counts.
func TestMailPartsSayThatTheStorageIsMoving(t *testing.T) {
	ctx := context.WithValue(t.Context(), sidecarViewFailureKey{}, func(err error) error {
		if errors.Is(err, sidecar.ErrEvsHolderOffline) {
			return fmt.Errorf("%w: %w", err, &sidecar.StorageSwitchingError{})
		}
		return err
	})
	backend := newTestMailBookBackend()
	backend.vaultErr = sidecar.ErrEvsHolderOffline
	state := newTestSidecarMail(t, backend).Book().read(ctx)
	if len(state.Unavailable) != 1 || state.Unavailable[0].Part != sidecarDeskPartVault || state.Unavailable[0].Code != SidecarStorageSwitching ||
		sidecarDeskBookOf(state).unavailable[sidecarDeskPartVault] != SidecarStorageSwitching {
		t.Errorf("the book's parts %+v", state.Unavailable)
	}
	if state := newTestSidecarMail(t, backend).Book().read(t.Context()); len(state.Unavailable) != 1 || state.Unavailable[0].Code != sidecarMailCodeHolderOffline {
		t.Errorf("with nothing that tells of it %+v", state.Unavailable)
	}
	reads := newTestMailReadBackend()
	reads.readErr = sidecar.ErrEvsHolderOffline
	if state := newTestSidecarMail(t, reads).Inbox().read(ctx); len(state.Unavailable) != 1 || state.Unavailable[0].Code != SidecarStorageSwitching {
		t.Errorf("the counts %+v", state.Unavailable)
	}
}
