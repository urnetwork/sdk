//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A browser that holds a key, and what its person is asked for.
type testPagePresence struct {
	isAbsent bool
	asked    []string
	// a press's answer
	pressed error
}

func (self *testPagePresence) Held() bool { return !self.isAbsent }

func (self *testPagePresence) Unlock(ctx context.Context) error { return errors.New("not here") }

func (self *testPagePresence) Check(ctx context.Context, save string, accepts string) sidecar.SidecarPresenceCheck {
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		self.asked = append(self.asked, save)
		return &bridge.WebAuthnEvidence{}, nil
	}
}

func (self *testPagePresence) Press(ctx context.Context, save string, facts []*sidecar.ApprovalLine) error {
	self.asked = append(self.asked, save+" press")
	if err := ctx.Err(); err != nil {
		return err
	}
	return self.pressed
}

// A save on ur.io's page that would turn automatic approvals on has no check there, so the core refuses it. The key
// origin's own sheet has one. The page's other saves ask as before.
func TestTurningApprovalsOnIsAskedInTheSheetAlone(t *testing.T) {
	presence := &testPagePresence{}
	owner := NewSidecarOfPage(t.Context(), nil)
	defer owner.Close()
	owner.SetPagePresence(presence)
	step := &sidecar.HarnessSaveStep{Save: sidecar.HarnessSaveApprovals}
	connect.AssertEqual(t, owner.pageSavePresence(t.Context(), step) == nil, true)
	connect.AssertEqual(t, len(presence.asked), 0)

	inSheet := withSidecarFramePresence(t.Context(), presence)
	_, err := owner.pageSavePresence(inSheet, step)([]byte("this change"))
	connect.AssertEqual(t, err, nil)
	_, err = owner.pageSavePresence(t.Context(), &sidecar.HarnessSaveStep{Save: sidecar.HarnessSaveInstructions})([]byte("another"))
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, presence.asked, []string{string(sidecar.HarnessSaveApprovals), string(sidecar.HarnessSaveInstructions)})

	presence.isAbsent = true
	_, err = owner.pageSavePresence(inSheet, step)([]byte("this change"))
	connect.AssertEqual(t, errors.Is(err, errSidecarPresenceNoSigner), true)
}

// The page's own controller neither prepares Automatic nor turns it on, whatever it is asked.
func TestAutoApprovalsOfThePageAreNeverTurnedOn(t *testing.T) {
	owner := NewSidecarOfPage(t.Context(), nil)
	defer owner.Close()
	owner.SetPagePresence(&testPagePresence{})
	view := owner.OpenAutoApprovalsViewController(nil)
	defer view.Close()
	view.Start()
	connect.AssertEqual(t, errors.Is(view.TurnOn(0), errSidecarViewUnavailable), true)
	connect.AssertEqual(t, errors.Is(view.TurnOn(1), errSidecarViewUnavailable), true)
	connect.AssertEqual(t, view.GetSnapshot().Review == nil, true)
}
