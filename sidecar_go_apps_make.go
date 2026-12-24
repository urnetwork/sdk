//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_apps_make.go -- "New Go app" in the Programs page's menu (DESIGN.md
// owner decision 1208): a name, and the core makes a folder of that name with a
// main.go and a go.mod that build and run as they stand. The app then opens the
// new Go app's page by its key.

import (
	"context"
	"errors"
	"strings"
)

// Why no Go app was made, beside the ids of the other acts.
const (
	// no folder can have the name: too long, or with a slash
	SidecarGoAppErrorName = "name"
	// a folder of that name is there, which was left as it is
	SidecarGoAppErrorExists = "exists"
	// the network's storage has no room
	SidecarGoAppErrorFull = "full"
	// an admin of the team has to make its first private repository
	SidecarGoAppErrorTeamNotReady = "team_not_ready"
)

// How the last MakeGoApp went. Immutable.
type SidecarGoAppMake struct {
	// the name that was asked for
	Name   string `json:"name"`
	Making bool   `json:"making"`
	// Why it was not made: a SidecarGoAppError* value or SidecarStaleOffline, and
	// the core's words, untrusted, for SidecarGoAppErrorFailed. The same name goes
	// on with what was cut short
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
	// the one that was made, for OpenGoAppViewController, "" until then
	Key string `json:"key"`
}

// Makes a Go app named name, which SidecarGoAppsSnapshot.Make tells of. It goes on
// when the page closes. Nothing where the snapshot does not offer it (CanMake),
// for no name, and while one is being made.
func (self *SidecarGoAppsViewController) MakeGoApp(name string) {
	self.do(func() {
		name := strings.TrimSpace(name)
		state := self.current()
		if name == "" || !state.canMake() || state.make != nil && state.make.Making {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarGoAppsState) {
			state.make = &SidecarGoAppMake{Name: name, Making: true}
		})
		sidecarViewSend(self.sidecarView, &self.makes, func(ctx context.Context) (string, error) {
			return self.source.makeApp(ctx, name)
		}, func(key string, err error) {
			sidecarViewSet(self.sidecarView, func(state *sidecarGoAppsState) {
				switch {
				case errors.Is(err, errSidecarViewLeft) || state.read.hidden != "":
					state.make = nil
				case err != nil:
					state.make = &SidecarGoAppMake{Name: name}
					state.make.ErrorId, state.make.ErrorText = sidecarGoAppErrorOf(err)
				default:
					state.make = &SidecarGoAppMake{Name: name, Key: key}
				}
			})
			if err == nil && !self.stopped {
				self.reader.ask(false)
			}
		})
	})
}

// The answer was seen: the new Go app is open, or the person closed the question.
// One that is being made goes on, and its answer is told.
func (self *SidecarGoAppsViewController) DismissMake() {
	self.do(func() {
		if last := self.current().make; last != nil && !last.Making {
			sidecarViewSet(self.sidecarView, func(state *sidecarGoAppsState) { state.make = nil })
		}
	})
}

// Whether a new one can be made: once the list was read, which a device without
// Go apps, or without the person's vault, cannot.
func (self *sidecarGoAppsState) canMake() bool {
	return self.read.hidden == "" && self.read.answered
}
