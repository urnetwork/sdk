//go:build !ios_extension && !js

package sdk

import (
	"context"
	"fmt"

	"github.com/urnetwork/sidecar"
)

func init() {
	registerSidecarComponentFactory(SidecarComponentMail, newSidecarMailComponent)
}

// The mail component's factory: the core's MailClient, which attaches to the core's generations as the "mail"
// component (sidecar/mail_component.go) and runs this device's receiver where policy grants the listen, the receiver
// hosting API, or errSidecarComponentNotEnrolled while the core has no network or identity to make it for.
func newSidecarMailComponent(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
	client, err := local.Mail()
	if err != nil {
		// no network or identity yet: it waits for the enrollment, or for the keychain at a restart
		return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
	}
	return client, nil
}

// This Sidecar's mail (§18.5): on the local backend nil unless the settings named mail and the core's mail component
// is attached, and on the remote backend its daemon's.
func (self *Sidecar) GetMail() *SidecarMail {
	mail, err := traceWithReturn(func() *SidecarMail {
		local, remote := self.backends()
		existing, settings, backend, closed := func() (*SidecarMail, *sidecarMailSettings, sidecarMailBackend, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.mail, self.mailSettings, self.mailBackend, self.closed
		}()
		if closed {
			return nil
		}
		if existing != nil {
			return existing
		}
		if settings == nil {
			settings = defaultSidecarMailSettings()
		}
		if backend == nil {
			switch {
			case local != nil:
				client, ok := self.component(SidecarComponentMail).(*sidecar.MailClient)
				if !ok || client == nil {
					return nil
				}
				backend = &sidecarMailCoreBackend{client: client, canSetUpStore: local.CanSetUpMailStore}
			case remote != nil:
				backend = &sidecarMailRemoteBackend{remote: remote}
			default:
				return nil
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil
		}
		if self.mail == nil {
			self.mail = newSidecarMail(self.ctx, backend, settings)
		}
		return self.mail
	})
	if err != nil {
		return nil
	}
	return mail
}

type sidecarMailAttached func()

func (self sidecarMailAttached) OnComponentsChanged() {
	self()
}

// Tells attached when this Sidecar's mail may have attached.
func (self *Sidecar) onMailAttached(attached func()) Sub {
	return self.AddComponentsListener(sidecarMailAttached(attached))
}
