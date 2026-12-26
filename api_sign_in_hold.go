//go:build !sidecar_page

package sdk

import "sync"

// Holds back what the api's rejection of the sign-in does here, while a request
// is on its way that ends that sign-in by itself (a person leaves their Team,
// sidecar_team_leave_view_controller.go). Whatever else the app asks meanwhile is
// refused as soon as the server has done it, and would sign the person out before
// the app heard why. Nothing is let through by it: the server refuses the
// sign-in all the same. The person's own sign-out is not held back.
type apiSignInHold struct {
	lock  sync.Mutex
	count int
	// the last rejection of each credential that came meanwhile
	client  func()
	network func()
}

// Until release, which rejects the credentials that were rejected meanwhile and
// are still the app's.
func (self *Api) holdRejectedSignIn() (release func()) {
	hold := &self.signInHold
	hold.lock.Lock()
	hold.count += 1
	hold.lock.Unlock()
	return sync.OnceFunc(func() {
		client, network := func() (client func(), network func()) {
			hold.lock.Lock()
			defer hold.lock.Unlock()
			hold.count -= 1
			if 0 < hold.count {
				return nil, nil
			}
			client, network = hold.client, hold.network
			hold.client, hold.network = nil, nil
			return
		}()
		// the client's ends both, so the app hears of one sign-out
		if client != nil {
			client()
		}
		if network != nil {
			network()
		}
	})
}

// Whether reject is kept for the end of a hold.
func (self *apiSignInHold) keeps(rejected *func(), reject func()) bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.count == 0 {
		return false
	}
	*rejected = reject
	return true
}
