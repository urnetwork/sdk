//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_left_data_ur.go -- sidecar_left_data_daemon.go for an app that may not read the state itself, a Mac's in its
// sandbox, whose ur goes on after the app's sign-out. The app asks that ur, which it can tell from any other: the daemon says
// whether the app started it (sidecar's cli/app_daemon_left.go).
//
//	the app's own runs  it says what is left. By the yes it ends, erases all of it and is gone; the app starts it again and
//	                    asks once more, since an ur that ends can't say what became of it
//	none runs           the app starts its own and asks that, but only where it had one before: a file in the app's state,
//	                    kept across a sign-out, says so and names nobody
//	another runs        it is the person's own, or the one that starts at their sign-in to the computer. Nothing goes; the
//	                    app says so where the file is there, and names ur logout

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	sidecarControlMethodLeft      = "daemon.left"
	sidecarControlMethodLeftErase = "daemon.left.erase"
)

const sidecarLeftFileName = ".sidecar_left"

// daemon.left's reply.
type sidecarControlLeft struct {
	AppStarted       bool  `json:"app_started"`
	Some             bool  `json:"some"`
	ByteCount        int64 `json:"byte_count"`
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
}

// Whether this app had an ur of its own on this computer since what was left there last went.
func (self *LocalState) hasSidecarLeft() bool {
	if self == nil {
		return false
	}
	_, err := os.Stat(filepath.Join(self.localStorageDir, sidecarLeftFileName))
	return err == nil
}

func (self *LocalState) setSidecarLeft(left bool) error {
	if self == nil || self.hasSidecarLeft() == left {
		return nil
	}
	path := filepath.Join(self.localStorageDir, sidecarLeftFileName)
	if left {
		return os.WriteFile(path, nil, LocalStorageFilePermissions)
	}
	return os.Remove(path)
}

// Whether what is left here is this app's ur's to say and to erase.
func (self *SidecarDaemon) asksItsUr() bool {
	return !self.settings.InApp && !self.host.canStart() && self.appStarter() != nil
}

func (self *SidecarDaemon) leftDataOfUr() (*SidecarLeftData, error) {
	left := &SidecarLeftData{}
	if self.api.GetByJwt() != "" || !self.localState.hasSidecarLeft() {
		return left, nil
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.tuning.StartTimeout)
	defer cancel()
	reply, err := self.askLeft(ctx)
	switch {
	case errors.Is(err, errSidecarLeftDataOtherUr):
		return &SidecarLeftData{Some: true, OtherUr: true}, nil
	case err != nil:
		return nil, err
	case !reply.Some:
		return left, self.localState.setSidecarLeft(false)
	}
	return &SidecarLeftData{Some: true, ByteCount: reply.ByteCount, LastUsedAtMillis: reply.LastUsedAtMillis}, nil
}

// An erase that began goes on without the app: the ur does it.
func (self *SidecarDaemon) eraseLeftDataOfUr() error {
	if self.api.GetByJwt() != "" {
		return errSidecarLeftDataInUse
	}
	ctx, cancel := context.WithTimeout(self.ctx, sidecarDaemonSignOutBound)
	defer cancel()
	reply, err := self.askLeft(ctx)
	if err != nil {
		return err
	}
	if reply.Some {
		// a sign-in while the ur started keeps what is there
		if self.api.GetByJwt() != "" {
			return errSidecarLeftDataInUse
		}
		// one that ended before its answer came is asked again below
		if err := self.callNobody(ctx, sidecarControlMethodLeftErase, true, nil); err != nil && !sidecarRemoteUnanswered(err) {
			return err
		}
		if err := self.awaitUrEnd(ctx); err != nil {
			return err
		}
		if reply, err = self.askLeft(ctx); err != nil && !errors.Is(err, errSidecarLeftDataOtherUr) {
			return err
		}
	}
	if reply != nil && reply.Some {
		return errors.New("something is left of the data on this device")
	}
	return self.localState.setSidecarLeft(false)
}

// What the ur that runs says is left, with the app's own started where none runs. errSidecarLeftDataOtherUr, beside what it
// says, for one that the app didn't start, and with nothing for one of another release.
func (self *SidecarDaemon) askLeft(ctx context.Context) (*sidecarControlLeft, error) {
	reply := &sidecarControlLeft{}
	err := self.callNobody(ctx, sidecarControlMethodLeft, false, reply)
	if err != nil && self.reasonOf(err) == SidecarDaemonReasonNoDaemon {
		if _, err := self.startThroughApp(ctx, sidecarDaemonIdentity{}); err != nil {
			return nil, err
		}
		err = self.callNobody(ctx, sidecarControlMethodLeft, false, reply)
	}
	switch {
	case err != nil && self.reasonOf(err) == SidecarDaemonReasonOtherVersion:
		return nil, errSidecarLeftDataOtherUr
	case err != nil:
		return nil, err
	case !reply.AppStarted:
		return reply, errSidecarLeftDataOtherUr
	}
	return reply, nil
}

func (self *SidecarDaemon) awaitUrEnd(ctx context.Context) error {
	for self.answers(ctx, sidecarDaemonIdentity{}) {
		select {
		case <-ctx.Done():
		case <-time.After(self.tuning.LookMinInterval):
		}
	}
	return ctx.Err()
}

func (self *SidecarDaemon) reasonOf(err error) string {
	reason, _ := self.host.reasonOf(err)
	return reason
}

// One call to the ur that runs, while nobody is signed in.
func (self *SidecarDaemon) callNobody(ctx context.Context, method string, confirmed bool, reply any) error {
	owner, backend, err := self.openIn(ctx, sidecarDaemonIdentity{})
	if err != nil {
		return err
	}
	defer owner.Close()
	return backend.call(ctx, method, nil, confirmed, reply)
}
