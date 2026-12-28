//go:build !ios_extension && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// This Sidecar's search (§18.5): nil unless the core's evs component is attached on the local backend, whose search
// reads evs's repos; on the remote backend the daemon's, which answers unavailable where it runs none.
func (self *Sidecar) GetSearch() *SidecarSearch {
	search, err := traceWithReturn(func() *SidecarSearch {
		local, remote := self.backends()
		existing, settings, backend, closed := func() (*SidecarSearch, *sidecarSearchSettings, sidecarSearchBackend, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.search, self.searchSettings, self.searchBackend, self.closed
		}()
		if closed {
			return nil
		}
		if existing != nil {
			return existing
		}
		if settings == nil {
			settings = defaultSidecarSearchSettings()
		}
		if backend == nil {
			switch {
			case local != nil:
				if component, ok := self.component(SidecarComponentEvs).(*sidecar.EvsComponent); !ok || component == nil {
					return nil
				}
				backend = &sidecarSearchCoreBackend{local: local}
			case remote != nil:
				backend = &sidecarSearchRemoteBackend{remote: remote, settings: settings}
			default:
				return nil
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil
		}
		if self.search == nil {
			self.search = newSidecarSearch(self.ctx, backend, settings, self.searchHost)
		}
		return self.search
	})
	if err != nil {
		return nil
	}
	return search
}
