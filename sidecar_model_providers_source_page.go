//go:build js && sidecar_page && !ios_extension

package sdk

// sidecar_model_providers_source_page.go -- the providers' page on ur.io, over the
// page's own core: a browser reaches no daemon.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// How often an open page looks for what another person answered. A call past a
// budget comes as an event (sidecar.SidecarEventComputeOverrun).
const sidecarPageProvidersRefreshInterval = 30 * time.Second

type sidecarPageProvidersCalls struct {
	owner *Sidecar
}

func newSidecarModelProvidersCalls(owner *Sidecar) sidecarModelProvidersCalls {
	return &sidecarPageProvidersCalls{owner: owner}
}

func (self *sidecarPageProvidersCalls) client() (*sidecar.ComputeClient, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarComputeNoCore
	}
	return core.ComputeClient()
}

func (self *sidecarPageProvidersCalls) overrunsView(ctx context.Context, cursor string) (*sidecar.ComputeOverrunsView, error) {
	client, err := self.client()
	if err != nil {
		return nil, err
	}
	return client.Overruns(ctx, cursor)
}

// The core asks the browser's own key where an answer changes the network's rules
// (pageSavePresence).
func (self *sidecarPageProvidersCalls) answerOverrun(ctx context.Context, decision sidecar.ComputeProviderDecision) error {
	client, err := self.client()
	if err != nil {
		return err
	}
	return client.AnswerOverrun(ctx, decision, sidecar.SidecarActConfirmed)
}

func (self *sidecarPageProvidersCalls) listenProviders(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	go func() {
		ticker := time.NewTicker(sidecarPageProvidersRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				changed()
			}
		}
	}()
	return newSub(cancel)
}
