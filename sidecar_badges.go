//go:build !ios_extension && !js

// The tab bar's badges (AN-26), from the counts the core already keeps, so the bar stays current on every screen with
// no tab's surface open in the background:
//
//	Badges()              {"v": 1, "burner_unread", "burner_unread_complete", "support_unread"}: the unread mail in the
//	                      member's All inboxes, the count the inbox's State answers (the core's MailInboxUnread.Inboxes),
//	                      with burner_unread_complete false where the core's scan stopped at its bound, so the count is
//	                      of the newest mail it read; and the person's unread support replies, the count Support's Unread
//	                      answers. A count is absent while its component is not there or the count does not read, never
//	                      a zero in its place. Whether an agent waits on the person (Q-UI-12's dot) is no count, and
//	                      the shell's tab says it (SidecarShellTab.NeedsYou)
//	AddBadgesListener(l)  OnBadgesChanged(badgesJson) once for each change of Badges' answer after it is added: mail
//	                      this device's core took in, support's conversation moving, the mail component attaching, and
//	                      every BadgesRefreshInterval for what no hint tells, as mail marked read on another device
//
// The listener follows the areas' rules (sidecar_areas.go): added before the first read, on a goroutine of its own,
// none after Close. A closed Sidecar answers no counts and calls nothing. Nothing here opens a surface: the counts are
// read from the core's support client and this SDK's attached mail component alone.
//
// A Sidecar attached to ur daemon reads the two counts its own surfaces read there (mail.unread and support.ls). Its
// listener reads them at each state event and every BadgesRefreshInterval, and hears its first answer too. Where the
// daemon answers neither, the badges are unavailable, which a listener never hears, rather than counts that went.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// The badges' version.
const sidecarBadgesVersion = 1

// A listener for the tab bar's badges: each change of Badges' answer, as its JSON.
type SidecarBadgesListener interface {
	OnBadgesChanged(badgesJson string)
}

// The badges as Badges answers them; each count absent where it could not be read.
type sidecarBadgesReply struct {
	Version              int    `json:"v"`
	BurnerUnread         *int64 `json:"burner_unread,omitempty"`
	BurnerUnreadComplete *bool  `json:"burner_unread_complete,omitempty"`
	SupportUnread        *int64 `json:"support_unread,omitempty"`
}

// The badges now, as versioned JSON (the file's comment).
func (self *Sidecar) Badges() (string, error) {
	return traceWithReturnError(func() (string, error) {
		reply, err := self.badges(self.badgesCtx(), defaultSidecarAreasSettings())
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(reply)
		return string(encoded), err
	})
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *Sidecar) badgesCtx() context.Context {
	if self != nil && self.ctx != nil {
		return self.ctx
	}
	return context.Background()
}

// The counts: none once closed, the local core's on the local backend, and the daemon's on the remote one. A count that
// does not read within settings' ReadTimeout is left out.
func (self *Sidecar) badges(ctx context.Context, settings *sidecarAreasSettings) (*sidecarBadgesReply, error) {
	reply := &sidecarBadgesReply{Version: sidecarBadgesVersion}
	local, remote, closed := self.areasBackends()
	switch {
	case closed || remote == nil && local == nil:
		return reply, nil
	case remote != nil:
		return sidecarBadgesOfDaemon(ctx, remote, settings)
	}
	if client, err := local.Support(); err == nil {
		if unread, err := client.UnreadReplies(); err == nil {
			count := int64(unread)
			reply.SupportUnread = &count
		}
	}
	if mail := self.attachedMail(); mail != nil {
		readCtx, cancel := context.WithTimeout(ctx, settings.ReadTimeout)
		defer cancel()
		if unread, err := mail.Unread(readCtx); err == nil && unread != nil {
			count := int64(unread.Inboxes)
			complete := unread.Complete
			reply.BurnerUnread = &count
			reply.BurnerUnreadComplete = &complete
		}
	}
	return reply, nil
}

// The counts the daemon keeps, as Inbox().State and Support().Unread read them. An error where neither read.
func sidecarBadgesOfDaemon(ctx context.Context, remote sidecarBackend, settings *sidecarAreasSettings) (*sidecarBadgesReply, error) {
	ctx, cancel := context.WithTimeout(ctx, settings.ReadTimeout)
	defer cancel()
	reply := &sidecarBadgesReply{Version: sidecarBadgesVersion}
	mailUnread, mailErr := (&sidecarMailRemoteBackend{remote: remote}).unread(ctx)
	if mailErr == nil {
		count, complete := int64(mailUnread.Inboxes), mailUnread.Complete
		reply.BurnerUnread, reply.BurnerUnreadComplete = &count, &complete
	}
	supportUnread, supportErr := sidecarSupportUnreadOfDaemon(ctx, remote)
	if supportErr == nil {
		count := int64(supportUnread)
		reply.SupportUnread = &count
	}
	if mailErr != nil && supportErr != nil {
		return nil, errors.Join(mailErr, supportErr)
	}
	return reply, nil
}

// This SDK's attached mail component, the one GetMail wraps; nil while none is attached and once closed.
func (self *Sidecar) attachedMail() *sidecar.MailClient {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil
	}
	client, _ := self.components[SidecarComponentMail].(*sidecar.MailClient)
	return client
}

// Adds listener for the badges until Close on the answer (the file's comment). On a closed Sidecar the listener is
// never called.
func (self *Sidecar) AddBadgesListener(listener SidecarBadgesListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		local, remote, closed := self.areasBackends()
		if listener == nil || closed || remote == nil && local == nil || self.events == nil {
			return newSub(func() {})
		}
		settings := defaultSidecarAreasSettings()
		wake := newSidecarAreasWake()
		removes := []func(){}
		if self.componentsNotify != nil {
			removes = append(removes, self.componentsNotify.add(wake))
		}
		if remote != nil {
			removes = append(removes, self.events.addListener(&sidecarAreasStateWake{wake: wake}))
		} else if client, err := local.Support(); err == nil {
			removes = append(removes, client.AddListener(func(update *sidecar.SupportUpdate) { wake.offer() }))
		}
		read := func(ctx context.Context) string {
			reply, err := self.badges(ctx, settings)
			if err != nil {
				return ""
			}
			encoded, err := json.Marshal(reply)
			if err != nil {
				return ""
			}
			return string(encoded)
		}
		changed := func() <-chan struct{} {
			mail := self.attachedMail()
			if mail == nil {
				return nil
			}
			_, changed := mail.ImapHints()
			return changed
		}
		return self.follow(&sidecarAreasFollow{
			read:     read,
			changed:  changed,
			wake:     wake,
			interval: settings.BadgesRefreshInterval,
			after:    time.After,
			tell:     listener.OnBadgesChanged,
			waits:    remote != nil,
		}, removes)
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}
