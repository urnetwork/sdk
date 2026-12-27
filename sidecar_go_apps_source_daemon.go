//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

package sdk

// sidecar_go_apps_source_daemon.go -- the Go apps of the ur daemon that this app
// stands on: each of the core's calls is one of the daemon's methods goapps.*,
// which answer the core's own types (the core's go_app_daemon.go). Such a call
// that waits, for a change or for another device, has a channel of its own, so
// that it holds no other call of the app.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// the wait before the daemon is asked again for what changed, after one
	// failure, and at most
	sidecarGoAppsWatchRetryWait    = time.Second
	sidecarGoAppsWatchRetryMaxWait = time.Minute
)

var errSidecarGoAppsNoAnswer = errors.New("the daemon's answer holds nothing")

// Safe for concurrent use.
type sidecarGoAppsDaemon struct {
	// the daemon's backend now, nil once the Sidecar has none
	remote func() sidecarBackend
}

// The Go apps of owner's daemon, nil where it stands on none.
func newSidecarGoAppsDaemon(owner *Sidecar) sidecarGoAppsCore {
	remote := func() sidecarBackend {
		_, remote := owner.viewBackends()
		return remote
	}
	if remote() == nil {
		return nil
	}
	return &sidecarGoAppsDaemon{remote: remote}
}

// What a daemon of an earlier version, which has no Go apps, answers every read and act.
var errSidecarGoAppsDaemonOlder = errSidecarViewUpdateRequired()

// The answer, or why the daemon did nothing as the core's own error.
func sidecarGoAppsDaemonAnswer(reply *sidecar.DaemonGoAppsReply, err error) (*sidecar.DaemonGoAppsReply, error) {
	if err := sidecarRemoteError(err); errors.Is(err, errSidecarRemoteNoMethod) {
		return nil, errSidecarGoAppsDaemonOlder
	} else if err != nil {
		return nil, err
	}
	if err := reply.Err(); err != nil {
		return nil, err
	}
	return reply, nil
}

func (self *sidecarGoAppsDaemon) call(ctx context.Context, method string, confirmed bool, paramsOf func(network string) any) (*sidecar.DaemonGoAppsReply, error) {
	remote := self.remote()
	if remote == nil {
		return nil, errSidecarRemoteOffline
	}
	return sidecarGoAppsDaemonAnswer(sidecarDaemonCall[sidecar.DaemonGoAppsReply](ctx, remote, method, confirmed, paramsOf))
}

// Something the person does, which answers nothing but why it was not done.
func (self *sidecarGoAppsDaemon) act(ctx context.Context, method string, paramsOf func(network string) any) error {
	_, err := self.call(ctx, method, true, paramsOf)
	return err
}

// Calls a method that waits, on poll, which is another's once the daemon is.
func (self *sidecarGoAppsDaemon) wait(ctx context.Context, poll **sidecarHarnessRemotePoll, method string, paramsOf func(network string) any) (*sidecar.DaemonGoAppsReply, error) {
	remote := self.remote()
	if remote == nil {
		return nil, errSidecarRemoteOffline
	}
	if *poll == nil || (*poll).remote != remote {
		if *poll != nil {
			(*poll).close()
		}
		*poll = newSidecarHarnessRemotePoll(remote)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer (*poll).endWithBackend(cancel)()
	network := sidecarBackendNetwork(remote)
	reply := &sidecar.DaemonGoAppsReply{}
	err := (*poll).call(ctx, method, paramsOf(network), reply)
	if err == nil && network != sidecarBackendNetwork(remote) {
		err = errSidecarViewNetworkChanged
	}
	return sidecarGoAppsDaemonAnswer(reply, err)
}

func (self *sidecarGoAppsDaemon) List(ctx context.Context) ([]*sidecar.GoApp, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsList, false, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network}
	})
	if err != nil {
		return nil, err
	}
	return reply.Apps, nil
}

// Asks the daemon for what changed, one long call after the other, until the
// answer runs. What changed while it could not be asked is told once it can.
func (self *sidecarGoAppsDaemon) Follow(changed func(key string, logOnly bool)) func() {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		var poll *sidecarHarnessRemotePoll
		defer func() {
			if poll != nil {
				poll.close()
			}
		}()
		cursor, retryWait := "", sidecarGoAppsWatchRetryWait
		for {
			reply, err := self.wait(ctx, &poll, sidecar.DaemonMethodGoAppsWatch, func(network string) any {
				return &sidecar.DaemonGoAppsWatchParams{Network: network, Cursor: cursor}
			})
			switch {
			case ctx.Err() != nil || errors.Is(err, errSidecarGoAppsDaemonOlder):
				return
			case err != nil:
				if sidecarViewWait(ctx, retryWait) != nil {
					return
				}
				retryWait = min(2*retryWait, sidecarGoAppsWatchRetryMaxWait)
				continue
			}
			cursor, retryWait = reply.Cursor, sidecarGoAppsWatchRetryWait
			if reply.All {
				changed("", false)
				continue
			}
			for _, change := range reply.Changes {
				changed(change.Key, change.LogOnly)
			}
		}
	}()
	return cancel
}

func (self *sidecarGoAppsDaemon) Resolve(ctx context.Context, address string) (string, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsResolve, false, func(network string) any {
		return &sidecar.DaemonGoAppsResolveParams{Network: network, Address: address}
	})
	if err != nil {
		return "", err
	}
	return reply.Key, nil
}

func (self *sidecarGoAppsDaemon) Page(ctx context.Context, key string) (*sidecar.GoAppPage, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsPage, false, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network, Key: key}
	})
	if err != nil {
		return nil, err
	}
	if reply.Page == nil || reply.Page.App == nil {
		return nil, errSidecarGoAppsNoAnswer
	}
	return reply.Page, nil
}

func (self *sidecarGoAppsDaemon) LogPage(ctx context.Context, args *sidecar.GoAppLogArgs) (*sidecar.GoAppLogPage, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsLog, false, func(network string) any {
		return &sidecar.DaemonGoAppsLogParams{Network: network, Key: args.Key, DeviceId: args.DeviceId, Search: args.Search, BeforeSeq: args.BeforeSeq, Limit: args.Limit}
	})
	if err != nil {
		return nil, err
	}
	return &sidecar.GoAppLogPage{Lines: reply.Lines, More: reply.More, AsOfMillis: reply.AsOfMillis}, nil
}

func (self *sidecarGoAppsDaemon) New(ctx context.Context, name string) (string, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsNew, true, func(network string) any {
		return &sidecar.DaemonGoAppsNewParams{Network: network, Name: name}
	})
	if err != nil {
		return "", err
	}
	return reply.Key, nil
}

// Build has no agent here: an agent's build comes from its own shell.
func (self *sidecarGoAppsDaemon) Build(ctx context.Context, key string, addModules bool, agent *sidecar.GoAppAgentRun) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsBuild, func(network string) any {
		return &sidecar.DaemonGoAppsBuildParams{Network: network, Key: key, AddModules: addModules}
	})
}

func (self *sidecarGoAppsDaemon) CancelBuild(ctx context.Context, key string) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsBuildCancel, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network, Key: key}
	})
}

// PrepareBuild is no act of the person's: they opened a page.
func (self *sidecarGoAppsDaemon) PrepareBuild(ctx context.Context, key string) error {
	_, err := self.call(ctx, sidecar.DaemonMethodGoAppsPrepare, false, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network, Key: key}
	})
	return err
}

func (self *sidecarGoAppsDaemon) CompilerKeptByteCount(ctx context.Context) (int64, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsKept, false, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network}
	})
	if err != nil {
		return 0, err
	}
	return reply.KeptByteCount, nil
}

func (self *sidecarGoAppsDaemon) RemoveCompilerKept(ctx context.Context) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsKeptRemove, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network}
	})
}

func (self *sidecarGoAppsDaemon) Review(ctx context.Context, key string) (*sidecar.GoAppReview, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsReview, false, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network, Key: key}
	})
	if err != nil {
		return nil, err
	}
	if reply.Review == nil {
		return nil, errSidecarGoAppsNoAnswer
	}
	return reply.Review, nil
}

func (self *sidecarGoAppsDaemon) Run(ctx context.Context, key string, digest string, permissionKeys []string) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsRun, func(network string) any {
		return &sidecar.DaemonGoAppsRunParams{Network: network, Key: key, Digest: digest, PermissionKeys: permissionKeys}
	})
}

func (self *sidecarGoAppsDaemon) Answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecar.GoAppAnswer) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsAnswer, func(network string) any {
		return &sidecar.DaemonGoAppsAnswerParams{Network: network, Key: key, QuestionKey: questionKey, Digest: digest, Answer: answer}
	})
}

func (self *sidecarGoAppsDaemon) Stop(ctx context.Context, key string, deviceId *sidecar.Id) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsStop, func(network string) any {
		return &sidecar.DaemonGoAppsDeviceParams{Network: network, Key: key, DeviceId: deviceId}
	})
}

func (self *sidecarGoAppsDaemon) Needed(ctx context.Context, key string, deviceId *sidecar.Id) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsKeep, func(network string) any {
		return &sidecar.DaemonGoAppsDeviceParams{Network: network, Key: key, DeviceId: deviceId}
	})
}

func (self *sidecarGoAppsDaemon) Withdraw(ctx context.Context, key string, permissionKey string) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsWithdraw, func(network string) any {
		return &sidecar.DaemonGoAppsWithdrawParams{Network: network, Key: key, PermissionKey: permissionKey}
	})
}

func (self *sidecarGoAppsDaemon) SetDayBudget(ctx context.Context, key string, nanoUsd int64) error {
	return self.act(ctx, sidecar.DaemonMethodGoAppsBudget, func(network string) any {
		return &sidecar.DaemonGoAppsBudgetParams{Network: network, Key: key, NanoUsd: nanoUsd}
	})
}

func (self *sidecarGoAppsDaemon) Places(ctx context.Context, key string) (*sidecar.GoAppPlaces, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGoAppsPlaces, false, func(network string) any {
		return &sidecar.DaemonGoAppsParams{Network: network, Key: key}
	})
	if err != nil {
		return nil, err
	}
	if reply.Places == nil {
		return nil, errSidecarGoAppsNoAnswer
	}
	return reply.Places, nil
}

// RunOn asks again until the other device started it or did not. The check is not
// used: the daemon asks for what it needs by itself.
func (self *sidecarGoAppsDaemon) RunOn(ctx context.Context, key string, deviceId sidecar.Id, digest string, permissionKeys []string, check sidecar.SidecarPresenceCheck) error {
	var poll *sidecarHarnessRemotePoll
	defer func() {
		if poll != nil {
			poll.close()
		}
	}()
	for {
		reply, err := self.wait(ctx, &poll, sidecar.DaemonMethodGoAppsRunOn, func(network string) any {
			return &sidecar.DaemonGoAppsRunOnParams{Network: network, Key: key, DeviceId: deviceId, Digest: digest, PermissionKeys: permissionKeys}
		})
		if err != nil || !reply.Waiting {
			return err
		}
	}
}
