//go:build !ios_extension && !js

// The SDK owns each local state directory until core teardown and the final write are complete (AN-33).

package sdk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The retryable error message from NewSidecarLocal when the state directory's owner has not finished.
const SidecarCodeStateDirBusy = "state_dir_busy"

// A real directory and the completion signal of the SDK Sidecar that owns it.
type sidecarStateDirOwner struct {
	path string
	info os.FileInfo
	done chan struct{}
}

var localSidecarStateDirs struct {
	stateLock sync.Mutex
	owners    []*sidecarStateDirOwner
}

// Reserves StateDir before the instance opens. Comparing file identity also covers paths through symlinks.
func claimSidecarStateDir(ctx context.Context, settings *SidecarSettings, done chan struct{}, waiting func()) (*sidecarStateDirOwner, error) {
	path := filepath.Clean(settings.StateDir)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return nil, sidecar.ErrSidecarStoreFailed
	}
	owner := &sidecarStateDirOwner{path: path, info: info, done: done}
	waitCtx := ctx
	var cancel context.CancelFunc
	for {
		previous := func() *sidecarStateDirOwner {
			localSidecarStateDirs.stateLock.Lock()
			defer localSidecarStateDirs.stateLock.Unlock()
			for _, previous := range localSidecarStateDirs.owners {
				if previous.path == path || os.SameFile(previous.info, info) {
					return previous
				}
			}
			if waitCtx.Err() != nil {
				return nil
			}
			localSidecarStateDirs.owners = append(localSidecarStateDirs.owners, owner)
			return owner
		}()
		if previous == owner {
			return owner, nil
		}
		if previous != nil && waitCtx.Err() == nil {
			if cancel == nil {
				waitCtx, cancel = context.WithTimeout(ctx, time.Duration(settings.StateDirCloseWaitMillis)*time.Millisecond)
				defer cancel()
			}
			if waiting != nil {
				waiting()
			}
			select {
			case <-previous.done:
				continue
			case <-waitCtx.Done():
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New(SidecarCodeStateDirBusy)
	}
}

// Releases the directory and publishes completion in the same critical section.
func (self *sidecarStateDirOwner) finish() {
	localSidecarStateDirs.stateLock.Lock()
	defer localSidecarStateDirs.stateLock.Unlock()
	localSidecarStateDirs.owners = slices.DeleteFunc(localSidecarStateDirs.owners, func(owner *sidecarStateDirOwner) bool {
		return owner == self
	})
	close(self.done)
}

// Admits local work that Close needs to join before handing the directory to another Sidecar.
func (self *Sidecar) beginLocalWork() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return false
	}
	self.localWork.Add(1)
	return true
}

func (self *Sidecar) finishClose() {
	if self.stateDirOwner != nil {
		self.stateDirOwner.finish()
	} else {
		close(self.closeDone)
	}
}

// Closes the Sidecar and answers once teardown has finished. Safe to call again and from a listener.
func (self *Sidecar) CloseWithCallback(callback SidecarResultCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			if self == nil || self.closeDone == nil {
				return sidecarResultOf("", sidecar.ErrSidecarClosed), nil
			}
			self.Close()
			<-self.closeDone
			return &SidecarResult{Ok: true}, nil
		})
		if callback != nil {
			trace(func() { callback.Result(result, err) })
		}
	}()
}
