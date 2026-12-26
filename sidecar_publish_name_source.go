//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_publish_name_source.go -- the public names of one computer of the
// person's (the core's DESIGN.md, 13.10): of the one the app runs on, by its ur
// daemon or on a Mac by the app's own Sidecar (sidecar_names_own.go), or of
// another, by the link to its harness. That computer checks each
// request itself, files it for a person's approval, and opens and ends the names.
// Nothing here approves.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The computer answered, and did nothing.
var errSidecarPublishNameRefused = errors.New("the computer refused it")

// It answered what is no answer.
var errSidecarPublishNameAnswer = errors.New("the computer's answer can't be read")

// One computer's names. An error of a computer that can give none has the state
// SidecarReadUnavailable, and a SidecarPublishNameUnavailable* value as its id.
type sidecarPublishNameSource interface {
	// Asks once, whatever becomes of the answer. network names the params' network,
	// "" where the way there is one network's alone.
	ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error
	// The person asks once more, so they may be asked for that computer's unlock too.
	again()
	// Keeps the way to it open until the answer closes.
	follow() Sub
	// The computer's name, untrusted; "" for this one, and where it isn't known.
	deviceName(ctx context.Context) string
}

func sidecarPublishNameUnavailable(id string, cause error) error {
	return &sidecarReadError{state: SidecarReadUnavailable, id: id, cause: cause}
}

// This computer's, by its daemon.
type sidecarPublishNameHere struct {
	remote sidecarBackend
}

func (self *sidecarPublishNameHere) ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error {
	// the person's own tap in the app is the confirmation
	content, err := sidecarDaemonCall[json.RawMessage](ctx, self.remote, method, true, paramsOf)
	if err != nil {
		return sidecarPublishNameHereError(err)
	}
	if json.Unmarshal(*content, answer) != nil {
		return errSidecarPublishNameAnswer
	}
	return nil
}

func sidecarPublishNameHereError(err error) error {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
		return sidecarPublishNameUnavailable(SidecarPublishNameUnavailableOldDevice, err)
	}
	return err
}

func (self *sidecarPublishNameHere) again() {
}

func (self *sidecarPublishNameHere) follow() Sub {
	return newSub(func() {})
}

func (self *sidecarPublishNameHere) deviceName(ctx context.Context) string {
	return ""
}

// Another computer's, by the link that manages the person's harness there.
type sidecarPublishNameThere struct {
	held *sidecarHarnessHeldLink
}

// The computer deviceId, for which nobody is asked and no link is opened before
// the person's own list, by which their Bridge page offers this one, holds it: a
// page of the browser can name any.
func newSidecarPublishNameThere(deviceId string, callerOf func() (*sidecarHarnessCaller, error)) *sidecarPublishNameThere {
	held := newSidecarHarnessHeldLink(SidecarHarnessDevice+":"+deviceId, callerOf)
	held.admits = func(ctx context.Context, caller *sidecarHarnessCaller) error {
		row, err := caller.rosterRow(ctx, held.device)
		switch {
		case err != nil && !sidecarHarnessErrorIs(err, sidecar.ErrRemoteHarnessUnavailable):
			return err
		case err != nil || row.Id != held.device:
			// none of theirs, or the Sidecar in an enclave
			return sidecarPublishNameUnavailable(SidecarPublishNameUnavailableNone, err)
		}
		return nil
	}
	return &sidecarPublishNameThere{held: held}
}

func (self *sidecarPublishNameThere) ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error {
	content, err := json.Marshal(paramsOf(""))
	if err != nil {
		return err
	}
	reply, caller, err := self.held.call(ctx, sidecar.HarnessRemoteNames, &sidecar.HarnessNamesCall{Method: method, Params: content})
	var readError *sidecarReadError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return ctx.Err()
	case sidecarHarnessErrorIs(err, sidecar.ErrHarnessNamesOutdated), sidecarHarnessErrorIs(err, sidecar.ErrHarnessRemoteOutdated):
		return sidecarPublishNameUnavailable(SidecarPublishNameUnavailableOldDevice, err)
	case errors.As(err, &readError), sidecarIsOffline(err):
		return err
	default:
		return &sidecarReadError{id: self.held.reachErrorId(ctx, caller, err), cause: err}
	}
	switch {
	case reply == nil || reply.Names == nil:
		return errSidecarPublishNameAnswer
	case reply.Names.Refusal == sidecar.HarnessNamesRefusalNone:
		return sidecarPublishNameUnavailable(SidecarPublishNameUnavailableNone, nil)
	case reply.Names.Refusal != "":
		return errSidecarPublishNameRefused
	case json.Unmarshal(reply.Names.Answer, answer) != nil:
		return errSidecarPublishNameAnswer
	}
	return nil
}

func (self *sidecarPublishNameThere) again() {
	self.held.askAgain()
}

func (self *sidecarPublishNameThere) follow() Sub {
	self.held.follow(1)
	return newSub(func() { self.held.follow(-1) })
}

func (self *sidecarPublishNameThere) deviceName(ctx context.Context) string {
	caller, err := self.held.callerOf()
	if err != nil {
		return ""
	}
	row, err := caller.rosterRow(ctx, self.held.device)
	if err != nil {
		return ""
	}
	return row.Name
}
