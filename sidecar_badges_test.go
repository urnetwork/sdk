//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A badges listener that runs a function.
type testFuncBadgesListener func(badgesJson string)

func (self testFuncBadgesListener) OnBadgesChanged(badgesJson string) {
	self(badgesJson)
}

// A count that did not read is absent, never a zero in its place; a zero that read is there.
func TestSidecarBadgesLeaveOutWhatDidNotRead(t *testing.T) {
	encoded, err := json.Marshal(&sidecarBadgesReply{Version: sidecarBadgesVersion})
	if err != nil || string(encoded) != `{"v":1}` {
		t.Fatalf("no counts: %s, %v", encoded, err)
	}
	zero := int64(0)
	complete := true
	encoded, err = json.Marshal(&sidecarBadgesReply{
		Version: sidecarBadgesVersion, BurnerUnread: &zero, BurnerUnreadComplete: &complete, SupportUnread: &zero,
	})
	if err != nil || string(encoded) != `{"v":1,"burner_unread":0,"burner_unread_complete":true,"support_unread":0}` {
		t.Fatalf("zero counts: %s, %v", encoded, err)
	}
}

// The badges agree with the surfaces they summarize: support's count is the one Support's Unread answers, and mail's the
// one the attached mail component's Unread answers, which the inbox's State reads; each is absent exactly where its
// surface refuses. No wrapper is made for them.
func TestSidecarBadgesMatchTheSurfaces(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	var canBuild atomic.Bool
	local := world.openWith(t, settings, &sidecarLocalOptions{
		componentFactories: map[string]sidecarComponentFactory{
			SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				if !canBuild.Load() {
					return nil, errSidecarComponentNotEnrolled
				}
				return sidecar.NewMailClient(&sidecar.MailClientArgs{Store: testEmptySidecarStore{}})
			},
		},
	})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")

	badges := func() *sidecarBadgesReply {
		t.Helper()
		encoded, err := local.Badges()
		if err != nil {
			t.Fatal(err)
		}
		reply := &sidecarBadgesReply{}
		if err := json.Unmarshal([]byte(encoded), reply); err != nil || reply.Version != 1 {
			t.Fatalf("badges %q: %v", encoded, err)
		}
		return reply
	}
	requireMatch := func(reply *sidecarBadgesReply) {
		t.Helper()
		supportUnread, supportErr := func() (int, error) {
			client, err := local.Core().Support()
			if err != nil {
				return 0, err
			}
			return client.UnreadReplies()
		}()
		switch {
		case supportErr != nil && reply.SupportUnread != nil:
			t.Fatalf("support's count refused (%v) but the badge holds %d", supportErr, *reply.SupportUnread)
		case supportErr == nil && (reply.SupportUnread == nil || *reply.SupportUnread != int64(supportUnread)):
			t.Fatalf("support's count is %d but the badge holds %v", supportUnread, reply.SupportUnread)
		}
		mail := local.attachedMail()
		if mail == nil {
			if reply.BurnerUnread != nil || reply.BurnerUnreadComplete != nil {
				t.Fatalf("no mail is attached but the badge holds %v", reply.BurnerUnread)
			}
			return
		}
		ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
		defer cancel()
		unread, err := mail.Unread(ctx)
		switch {
		case err != nil && reply.BurnerUnread != nil:
			t.Fatalf("mail's count refused (%v) but the badge holds %d", err, *reply.BurnerUnread)
		case err == nil && (reply.BurnerUnread == nil || *reply.BurnerUnread != int64(unread.Inboxes) ||
			reply.BurnerUnreadComplete == nil || *reply.BurnerUnreadComplete != unread.Complete):
			t.Fatalf("mail's count is %+v but the badge holds %v", unread, reply.BurnerUnread)
		}
	}

	// before the mail component attaches, there is no mail count
	if local.attachedMail() != nil {
		t.Fatal("mail attached before the enrollment")
	}
	requireMatch(badges())

	// once it attaches, its count is the component's own
	canBuild.Store(true)
	if waiting := local.addDeferredComponents(local.Core()); len(waiting) != 0 {
		t.Fatalf("still waiting: %v", waiting)
	}
	if local.attachedMail() == nil {
		t.Fatal("the mail component did not attach")
	}
	requireMatch(badges())

	// reading the badges made no surface's wrapper
	local.stateLock.Lock()
	made := local.mail != nil || local.agents != nil
	local.stateLock.Unlock()
	if made {
		t.Fatal("the badges made a surface's wrapper")
	}
}

// The listener's settings follow the mail inbox's own call bound and cadence, whose count the burner badge shows.
func TestSidecarBadgesSettingsFollowTheInbox(t *testing.T) {
	settings := defaultSidecarAreasSettings()
	mail := defaultSidecarMailSettings()
	if settings.ReadTimeout != mail.CallTimeout || settings.BadgesRefreshInterval != mail.InboxRefreshInterval {
		t.Fatalf("settings %+v, mail's %v and %v", settings, mail.CallTimeout, mail.InboxRefreshInterval)
	}
	if settings.ReadTimeout <= 0 || settings.BadgesRefreshInterval < time.Second {
		t.Fatalf("settings %+v", settings)
	}
}
