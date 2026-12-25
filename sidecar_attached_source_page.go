//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_attached_source_page.go -- the attached runs of the core in ur.io's page Worker.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

// Between two reads of the runs while the page shows them, as in the apps (sidecarHarnessRunsSettings).
const sidecarPageAttachedInterval = 2 * time.Second

// See sidecarAttachedCalls.
type sidecarAttachedPageCalls struct {
	owner *Sidecar
}

func newSidecarAttachedSource(owner *Sidecar) sidecarAttachedSource {
	return &sidecarAttachedRunsSource{sidecarAttachedCalls: &sidecarAttachedPageCalls{owner: owner}, sidecarModelTiersOwner: &sidecarModelTiersOwner{owner: owner}}
}

// See sidecarAttachedCalls. The core tells of no change, so what it answers is compared, by a digest: the texts are not
// kept twice.
func (self *sidecarAttachedPageCalls) watch(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	go func() {
		held := [sha256.Size]byte{}
		for {
			offers, offersErr := self.call(ctx, "runs.offers", "")
			runs, runsErr := self.call(ctx, "runs.list", "")
			if ctx.Err() != nil {
				return
			}
			digest := [sha256.Size]byte{}
			if offersErr == nil && runsErr == nil {
				digest = sha256.Sum256([]byte(offers + "\x00" + runs))
			}
			if digest != held {
				held = digest
				changed()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(sidecarPageAttachedInterval):
			}
		}
	}()
	return newSub(cancel)
}

// See sidecarAttachedCalls. Every write is the person's own act on the page.
func (self *sidecarAttachedPageCalls) call(ctx context.Context, method string, requestJson string) (string, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return "", &sidecarReadError{state: SidecarReadUnavailable}
	}
	answer, err := core.AttachedRunAsPerson(ctx, method, json.RawMessage(requestJson))
	return string(answer), err
}

// See sidecarAttachedCalls.
func (self *sidecarAttachedPageCalls) isLocal() bool {
	return true
}

// See sidecarAttachedCalls.
func (self *sidecarAttachedPageCalls) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, id)
}
