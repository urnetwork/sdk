//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_left_open_source_page.go -- the threads of the harness in the core of ur.io's page Worker.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long a review that could not be read waits for the next try. As in the apps.
const sidecarPageThreadsRetryDelay = 5 * time.Second

// See sidecarLeftOpenThreads.
type sidecarPageLeftOpenThreads struct {
	owner *Sidecar
}

func newSidecarLeftOpenThreads(owner *Sidecar) sidecarLeftOpenThreads {
	return &sidecarPageLeftOpenThreads{owner: owner}
}

// See sidecarLeftOpenThreads. The core's wait ends at each change.
func (self *sidecarPageLeftOpenThreads) watch(changed func(review *sidecar.ThreadReview)) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	go func() {
		cursor := ""
		first := true
		for ctx.Err() == nil {
			var review *sidecar.ThreadReview
			page, err := sidecarPageHarnessOf(self.owner)
			if err == nil {
				review, err = page.harness.WatchThreads(ctx, cursor)
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil || review == nil || review.Cursor == "" {
				if first || cursor != "" {
					changed(nil)
				}
				cursor, first = "", false
				select {
				case <-ctx.Done():
				case <-time.After(sidecarPageThreadsRetryDelay):
				}
				continue
			}
			if first || review.Cursor != cursor {
				changed(review)
			}
			cursor, first = review.Cursor, false
		}
	}()
	return newSub(cancel)
}

// See sidecarLeftOpenThreads.
func (self *sidecarPageLeftOpenThreads) review(ctx context.Context) (*sidecar.ThreadReview, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	return page.harness.ThreadReview(ctx)
}

// See sidecarLeftOpenThreads. A page keeps no folder: these are the sessions whose work goes with the tab
// (sidecar_unsaved_work_view_controller.go).
func (self *sidecarPageLeftOpenThreads) keptCount(ctx context.Context) (int, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return 0, err
	}
	held, err := page.harness.MemoryWork(ctx)
	return len(held), err
}

// See sidecarLeftOpenThreads. A page is no device that is asked for one.
func (self *sidecarPageLeftOpenThreads) watchNoneHeld(told func(none bool)) Sub {
	told(true)
	return newSub(func() {})
}

// See sidecarLeftOpenThreads.
func (self *sidecarPageLeftOpenThreads) deviceNames(ctx context.Context) map[string]string {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return map[string]string{}
	}
	return page.deviceNames(ctx)
}

// See sidecarLeftOpenThreads.
func (self *sidecarPageLeftOpenThreads) agentNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	if page, err := sidecarPageHarnessOf(self.owner); err == nil {
		for _, agent := range page.harness.Agents() {
			names[agent.Id().String()] = sidecarSessionLine(agent.Name())
		}
	}
	return names
}

// See sidecarLeftOpenThreads.
func (self *sidecarPageLeftOpenThreads) acknowledge(ctx context.Context, notice string) error {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return err
	}
	return page.harness.AcknowledgeThreadDigest(notice)
}

// See sidecarLeftOpenThreads.
func (self *sidecarPageLeftOpenThreads) preview(ctx context.Context, choice *sidecar.ThreadChoice) (*sidecar.ThreadPreview, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	return page.harness.PreviewThread(ctx, choice)
}

// See sidecarLeftOpenThreads. The core here answers what it did.
func (self *sidecarPageLeftOpenThreads) apply(ctx context.Context, choice *sidecar.ThreadChoice, digest string) error {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return err
	}
	err = page.harness.ApplyThread(ctx, choice, digest, sidecar.SidecarActConfirmed)
	if sidecarLeftOpenIsChanged(err) {
		return errSidecarLeftOpenChanged
	}
	return err
}
