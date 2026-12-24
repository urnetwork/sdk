//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Calls to `ur daemon` that a wrapper shares (sidecar_backend.go has the session they go on): the id of a call the
// daemon does not serve, and a session of a wrapper's own for calls that wait in the daemon.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Makes one call. A daemon with no such method answers errSidecarRemoteNoMethod.
func sidecarRemoteCall(ctx context.Context, remote sidecarBackend, method string, params any, confirmed bool, result any) error {
	return sidecarRemoteError(remote.call(ctx, method, params, confirmed, result))
}

// The error of a call, with a method the daemon does not have as errSidecarRemoteNoMethod.
func sidecarRemoteError(err error) error {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
		return errSidecarRemoteNoMethod
	}
	return err
}

// Whether a daemon refused a param it does not know, which one older than the param does.
func sidecarRemoteParamUnknown(err error) bool {
	var refusal *sidecarControlError
	return errors.As(err, &refusal) && strings.Contains(refusal.Message, "unknown field")
}

// A daemon's refusal, which is an error's text: every one of known whose text it holds is that error here too, as it
// is where the same call runs in process.
type sidecarRemoteKnownError struct {
	refusal *sidecarControlError
	known   []error
}

func (self *sidecarRemoteKnownError) Error() string {
	return self.refusal.Message
}

func (self *sidecarRemoteKnownError) Unwrap() []error {
	return append([]error{self.refusal}, self.known...)
}

// Names the errors of known that the daemon's refusal carries. Any other error stands as it is.
func sidecarRemoteKnown(err error, known ...error) error {
	var refusal *sidecarControlError
	if !errors.As(err, &refusal) {
		return err
	}
	carried := []error{}
	for _, each := range known {
		if strings.Contains(refusal.Message, each.Error()) {
			carried = append(carried, each)
		}
	}
	if len(carried) == 0 {
		return err
	}
	return &sidecarRemoteKnownError{refusal: refusal, known: carried}
}

// Whether an act's outcome is not known: it may have been sent, and no answer came.
func sidecarRemoteUnanswered(err error) bool {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		return refusal.Code == sidecarControlCodeTimeout
	}
	return err != nil && !errors.Is(err, errSidecarRemoteNoMethod)
}

// Whether the daemon answered and refused, rather than the session having failed.
func sidecarRemoteRefused(err error) bool {
	var refusal *sidecarControlError
	return errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteNoMethod)
}

// A control session apart from the app's one session, whose calls take turns: a call that waits in the daemon for a
// change, a person or a model must not hold up the others. It dials at its first call, and again after a session that
// failed. For one goroutine at a time.
type sidecarRemoteSession struct {
	remote  sidecarBackend
	channel sidecarControlChannel
}

func newSidecarRemoteSession(remote sidecarBackend) *sidecarRemoteSession {
	return &sidecarRemoteSession{remote: remote}
}

// A backend that opens sessions beside the app's one.
type sidecarRemoteDialer interface {
	dialOwn(ctx context.Context) (sidecarControlChannel, error)
}

// Whether the next call dials: what the daemon keeps for a session, such as the version of a state it sent, does not
// hold for that call.
func (self *sidecarRemoteSession) dials() bool {
	_, ok := self.remote.(sidecarRemoteDialer)
	return ok && self.channel == nil
}

func (self *sidecarRemoteSession) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if _, ok := self.remote.(sidecarRemoteDialer); !ok {
		// a host with one session: the call takes its turn on it
		return sidecarRemoteCall(ctx, self.remote, method, params, confirmed, result)
	}
	if err := self.open(ctx); err != nil {
		return err
	}
	err := sidecarRemoteError(self.channel.call(ctx, method, params, confirmed, result))
	if err != nil && !sidecarRemoteRefused(err) {
		self.close()
		return errors.Join(errSidecarRemoteOffline, err)
	}
	return err
}

// Dials where the next call would. An error is that nothing was asked.
func (self *sidecarRemoteSession) open(ctx context.Context) error {
	dialer, ok := self.remote.(sidecarRemoteDialer)
	if !ok || self.channel != nil {
		return nil
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return errors.Join(errSidecarRemoteOffline, err)
	}
	self.channel = channel
	return nil
}

// A session that hands on what the daemon says before it answers.
type sidecarNotifiedChannel interface {
	callNotified(ctx context.Context, method string, params any, confirmed bool, result any, notified func(method string, params json.RawMessage)) error
}

// A call that a person's act in the daemon's care keeps open, with each notice before its answer. Only on a session of
// its own, so a host with one has no such call: errSidecarRemoteNoMethod. An error of errSidecarRemoteNotSent says that
// nothing was asked. The end of ctx closes the session, and what waits in the daemon ends with it.
func (self *sidecarRemoteSession) callNotified(ctx context.Context, method string, params any, confirmed bool, result any, notified func(method string, params json.RawMessage)) error {
	if _, ok := self.remote.(sidecarRemoteDialer); !ok {
		return errSidecarRemoteNoMethod
	}
	if err := self.open(ctx); err != nil {
		return errors.Join(errSidecarRemoteNotSent, err)
	}
	channel, ok := self.channel.(sidecarNotifiedChannel)
	if !ok {
		return errSidecarRemoteNoMethod
	}
	err := sidecarRemoteError(channel.callNotified(ctx, method, params, confirmed, result, notified))
	if err != nil && !sidecarRemoteRefused(err) {
		self.close()
		return errors.Join(errSidecarRemoteOffline, err)
	}
	return err
}

func (self *sidecarRemoteSession) close() {
	if self.channel != nil {
		self.channel.close()
		self.channel = nil
	}
}
