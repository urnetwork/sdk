//go:build sidecar_testhooks && !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

import (
	"context"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A directory whose evs keeps the presence check of a decision that syncs it, and then answers nothing. A sync that no
// decision asked for carries none and is not kept.
type testAccessDecisionCards struct {
	sidecar.DirectoryCardsUnavailable
	checks chan sidecar.SidecarPresenceCheck
}

func (self *testAccessDecisionCards) ReadCards(ctx context.Context, repoId sidecar.Id, afterVersion uint64) (*sidecar.DirectoryCardsChanges, error) {
	if check := sidecar.DirectoryDecideCheckForTest(ctx); check != nil {
		select {
		case self.checks <- check:
		default:
		}
	}
	return self.DirectoryCardsUnavailable.ReadCards(ctx, repoId, afterVersion)
}

// The app's decision on a request for access carries the person's presence check into the directory's decision, whose
// statements a network's log takes only under it: with none, the core refuses a person's own request (DESIGN 16.6).
func TestAnAccessDecisionCarriesThePersonsCheck(t *testing.T) {
	core := newTestEnrolledSidecar(t).Core()
	client, err := core.DirectoryClient()
	if err != nil {
		t.Fatal(err)
	}
	auth := &testNativeDirectoryAuth{repoId: sidecar.NewId(), writerId: core.Identity().SidecarId, memberId: sidecar.NewId(), pin: &bridge.AuthPin{Version: 1, Chain: make([]byte, 32)}}
	cards := &testAccessDecisionCards{checks: make(chan sidecar.SidecarPresenceCheck, 1)}
	client.Bind(cards, func() sidecar.DirectoryAuthView { return auth })
	client.SetSyncOnAskForTest(true)
	signer := newTestWebAuthnPresenceSigner(t)
	backend := &sidecarApprovalsCoreBackend{local: core}
	item := &SidecarApprovalItem{ApprovalId: newId([16]byte(sidecar.NewId())), source: sidecarApprovalSourceAccess}
	// the directory holds no such request, which the core says once it has synced for the decision
	if _, err := backend.decide(t.Context(), item, SidecarDecisionApprove, nil, signer); err == nil {
		t.Fatal("a request the directory does not hold was decided")
	}
	select {
	case check := <-cards.checks:
		evidence, err := check([]byte("the countersigned bytes"))
		if err != nil || !slices.Equal(evidence.GetKeyId(), signer.keyId) {
			t.Errorf("the decision's check answers %v, %v, not the person's key", evidence, err)
		}
	default:
		t.Fatal("the directory's decision has no presence check, though the person's key is there to answer it")
	}
}
