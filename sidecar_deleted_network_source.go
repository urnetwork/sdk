//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_deleted_network_source.go -- the deleted network of a Sidecar that is
// still there to ask: ur daemon's on a computer, or the page's own core. It says
// so in its state once the server has refused its own token as one of a deleted
// network, also after a restart, and erases by the core's rules
// (identity_erase.go, network.erase).

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodNetworkErase   = "network.erase"
	sidecarControlMethodNetworkUnsaved = "network.unsaved_work"
)

// The network of either call, the one shown.
type sidecarDeletedNetworkParams struct {
	Network string `json:"network"`
}

var errSidecarNoSidecar = errors.New("no sidecar is here to ask")

var errSidecarNoDeletedNetwork = errors.New("no network of this device was deleted")

// The page of a computer or a browser whose account or team is gone. kindId is
// what the app knows of the sign-in it lost, a SidecarDeletedNetwork* kind, and
// networkName its name, "" for unknown. It ends with the Sidecar.
func (self *Sidecar) OpenDeletedNetworkViewController(kindId string, networkName string) *SidecarDeletedNetworkViewController {
	// the page needs no keychain, and a deleted network's opens no more
	ctx := context.WithValue(self.ctx, sidecarViewUserKey{}, nil)
	return newSidecarDeletedNetworkViewController(ctx, newSidecarOwnDeletedSource(self, kindId, networkName))
}

type sidecarOwnDeletedSource struct {
	owner       *Sidecar
	kindId      string
	networkName string
	listeners   *connect.CallbackList[func()]

	stateLock sync.Mutex
	// the one asked to be erased, which the Sidecar names no more once that began;
	// nil for none, and again once it is gone
	asked *sidecarDeletedNetwork
	// the last one that is gone, while the Sidecar's state may still name it
	erasedId string
}

func newSidecarOwnDeletedSource(owner *Sidecar, kindId string, networkName string) *sidecarOwnDeletedSource {
	switch kindId {
	case SidecarDeletedNetworkAccount, SidecarDeletedNetworkTeam:
	default:
		kindId = SidecarDeletedNetworkEither
	}
	return &sidecarOwnDeletedSource{owner: owner, kindId: kindId, networkName: networkName, listeners: connect.NewCallbackList[func()]()}
}

// See sidecarDeletedNetworkSource.
func (self *sidecarOwnDeletedSource) networks() []sidecarDeletedNetwork {
	asked, erasedId := func() (*sidecarDeletedNetwork, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.asked, self.erasedId
	}()
	if asked != nil {
		return []sidecarDeletedNetwork{*asked}
	}
	if network, ok := self.deleted(); ok && network.id != erasedId {
		return []sidecarDeletedNetwork{network}
	}
	return nil
}

// The network whose end this Sidecar was told of.
func (self *sidecarOwnDeletedSource) deleted() (sidecarDeletedNetwork, bool) {
	if self.owner.GetStateReason() != string(sidecar.SidecarReasonNetworkDeleted) {
		return sidecarDeletedNetwork{}, false
	}
	id := ""
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		if networkId := core.NetworkId(); networkId != nil {
			id = networkId.String()
		}
	case remote != nil:
		id = sidecarBackendNetwork(remote)
	}
	return sidecarDeletedNetwork{id: id, networkId: id, kindId: self.kindId, name: sidecarShownText(self.networkName)}, id != ""
}

// See sidecarDeletedNetworkSource.
func (self *sidecarOwnDeletedSource) unsaved(ctx context.Context, id string) (*sidecarUnsavedSessions, error) {
	core, remote := self.owner.viewBackends()
	return readSidecarUnsavedSessions(ctx, core, remote, id)
}

// Counts the sessions with unsaved work, and the changes the storage doesn't have, of the network that core is in, or of
// networkId in ur daemon.
func readSidecarUnsavedSessions(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend, networkId string) (*sidecarUnsavedSessions, error) {
	ctx, cancel := context.WithTimeout(ctx, sidecarDeletedNetworkUnsavedTimeout)
	defer cancel()
	switch {
	case core != nil:
		return sidecarCoreUnsavedSessions(ctx, core)
	case remote != nil:
		return readSidecarDaemonUnsaved(ctx, remote.call, networkId)
	}
	return nil, errSidecarNoSidecar
}

func readSidecarDaemonUnsaved(ctx context.Context, call sidecarEraseCall, networkId string) (*sidecarUnsavedSessions, error) {
	var unsaved struct {
		SessionCount  int  `json:"session_count"`
		UnreadCount   int  `json:"unread_count"`
		ChangeCount   int  `json:"change_count"`
		ChangesUnread bool `json:"changes_unread"`
	}
	if err := call(ctx, sidecarControlMethodNetworkUnsaved, &sidecarDeletedNetworkParams{Network: networkId}, false, &unsaved); err != nil {
		return nil, err
	}
	return &sidecarUnsavedSessions{
		sessionCount: unsaved.SessionCount, unreadCount: unsaved.UnreadCount, changeCount: unsaved.ChangeCount, changesUnread: unsaved.ChangesUnread,
	}, nil
}

// See sidecarDeletedNetworkSource. A daemon that left something finishes at its own next start, before any network opens,
// and takes no second call for it.
func (self *sidecarOwnDeletedSource) erase(id string, done func(err error)) {
	set := func(asked *sidecarDeletedNetwork) {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.asked = asked; asked == nil {
				self.erasedId = id
			}
		}()
		for _, changed := range self.listeners.Get() {
			changed()
		}
	}
	network := sidecarDeletedNetwork{id: id, networkId: id, kindId: self.kindId, name: sidecarShownText(self.networkName), erase: sidecarDeletedNetworkEraseRuns}
	running := network
	set(&running)
	go func() {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseNow(id) })
		if err == nil {
			set(nil)
		} else {
			network.erase = sidecarDeletedNetworkEraseFailed
			core, _ := self.owner.viewBackends()
			if _, named := self.deleted(); core == nil && !named {
				network.erase = sidecarDeletedNetworkEraseWaits
			}
			set(&network)
		}
		done(err)
	}()
}

func (self *sidecarOwnDeletedSource) eraseNow(id string) error {
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		networkId, err := sidecar.ParseId(id)
		if err != nil {
			return err
		}
		return core.EraseDeletedNetwork(self.owner.ctx, networkId, sidecar.SidecarActConfirmed, false)
	case remote != nil:
		return withSidecarEraseCalls(self.owner.ctx, remote, func(ctx context.Context, call sidecarEraseCall) error {
			// the network named is the one shown: the daemon refuses it unless it heard itself that its account is gone
			return call(ctx, sidecarControlMethodNetworkErase, &sidecarDeletedNetworkParams{Network: id}, true, nil)
		})
	}
	return errSidecarNoDeletedNetwork
}

// How long ur daemon may take: it ends all it runs of the network first. One that takes longer goes on by itself.
const sidecarDeletedNetworkEraseTimeout = 2 * time.Minute

// See sidecarControlChannel's call.
type sidecarEraseCall func(ctx context.Context, method string, params any, confirmed bool, result any) error

// Runs erase, which asks ur daemon for what a person confirmed, over a session of its own that this Sidecar's close
// doesn't end: the hold on the daemon closes the Sidecar as soon as it hears that the network ended
// (SidecarDaemon.apply), which is before the daemon answers that the network is erased.
func withSidecarEraseCalls(ctx context.Context, remote sidecarBackend, erase func(ctx context.Context, call sidecarEraseCall) error) error {
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok {
		return erase(ctx, remote.call)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sidecarDeletedNetworkEraseTimeout)
	defer cancel()
	channel, err := backend.dial(ctx)
	if err != nil {
		return errors.Join(errSidecarRemoteNotSent, err)
	}
	defer channel.close()
	return erase(ctx, func(ctx context.Context, method string, params any, confirmed bool, result any) error {
		err := channel.call(ctx, method, params, confirmed, result)
		var refusal *sidecarControlError
		if err != nil && !errors.As(err, &refusal) {
			return errors.Join(errSidecarRemoteOffline, err)
		}
		return err
	})
}

// See sidecarDeletedNetworkSource.
func (self *sidecarOwnDeletedSource) listen(changed func()) (stop func()) {
	id := self.listeners.Add(changed)
	sub := self.owner.AddEventListener(sidecarDeletedNetworkEvents(changed))
	return func() {
		self.listeners.Remove(id)
		sub.Close()
	}
}

// A listener of the events that carry a state.
type sidecarDeletedNetworkEvents func()

// See SidecarEventListener.
func (self sidecarDeletedNetworkEvents) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventState) {
		self()
	}
}
