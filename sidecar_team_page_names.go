//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"maps"
	"sync"

	"github.com/urnetwork/connect"
)

// The most people whose addresses the page may say.
const sidecarTeamPagePeopleCount = 5000

// The addresses of the Team's people as the page's own sign-in reads them from the server, which every page of the Team
// over one Sidecar shares: the page's Worker has no sign-in, and the policy names most people by id alone. Safe for
// concurrent use; the zero value knows nobody.
type sidecarTeamPageNames struct {
	stateLock sync.Mutex
	// by member id, "" for a person of whom the server has no address
	emails map[string]string
	// moves with every address
	stamp     uint64
	listeners *connect.CallbackList[func()]
}

func (self *sidecarTeamPageNames) callbacks() *connect.CallbackList[func()] {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.listeners == nil {
		self.listeners = connect.NewCallbackList[func()]()
	}
	return self.listeners
}

// Hears an address change on any page, until the answer closes.
func (self *sidecarTeamPageNames) listen(changed func()) Sub {
	callbacks := self.callbacks()
	callbackId := callbacks.Add(changed)
	return newSub(func() { callbacks.Remove(callbackId) })
}

// Takes a person's address. One that is no member's id, and one past the most, is left out.
func (self *sidecarTeamPageNames) say(memberId string, email string) {
	id, err := connect.ParseId(memberId)
	if err != nil {
		return
	}
	said := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		last, known := self.emails[id.String()]
		if known && last == email || !known && sidecarTeamPagePeopleCount <= len(self.emails) {
			return false
		}
		if self.emails == nil {
			self.emails = map[string]string{}
		}
		self.emails[id.String()] = email
		self.stamp += 1
		return true
	}()
	if said {
		for _, changed := range self.callbacks().Get() {
			changed()
		}
	}
}

// The addresses by member id, and their stamp. A copy.
func (self *sidecarTeamPageNames) all() (map[string]string, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return maps.Clone(self.emails), self.stamp
}
