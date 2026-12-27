//go:build !ios_extension && !js

// Connections() of an app on a desktop's daemon (DESIGN-COMPUTE §15.3, §25.5, §25.7): each read and act as the daemon's
// connections method of it (the core's oauth_daemon_methods.go), in the shapes the core in process answers. A sign-in runs
// on a control session of its own, since the person takes their time in the browser: the daemon runs it and its loopback
// takes the redirect, the app's browser seam opens the page, and closing the app, or leaving the page, ends it.

package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// A daemon's reply to a list, in the core's shape: what the daemon answers beside it is left out.
func readRemoteSidecarConnections[T any](ctx context.Context, remote sidecarBackend, method string, params any) (string, error) {
	rows := []T{}
	refusal, err := sidecarConnectionsCallInto(ctx, remote, method, params, false, &rows)
	if err != nil {
		return "", err
	}
	if refusal != nil {
		return "", sidecarConnectionsRefused(refusal)
	}
	if rows == nil {
		rows = []T{}
	}
	data, err := json.Marshal(rows)
	return string(data), err
}

// The member's connection labeled label, as the daemon reads it.
func sidecarRemoteConnectionView(ctx context.Context, remote sidecarBackend, label string) (*sidecar.ConnectionView, error) {
	view := &sidecar.ConnectionView{}
	refusal, err := sidecarConnectionsCallInto(ctx, remote, sidecar.DaemonMethodConnectionsShow,
		&sidecar.DaemonConnectionLabelParams{Network: sidecarSupportNetwork(remote), Label: label}, false, view)
	if err != nil {
		return nil, err
	}
	if refusal != nil {
		return nil, sidecarConnectionsRefused(refusal)
	}
	return view, nil
}

// sidecarConnectionsCallInto for an act the daemon does at once, the person's confirmed one, on a session of its own: it may
// ask a provider first.
func sidecarConnectionsCallApart(ctx context.Context, remote sidecarBackend, method string, params any, result any) (*sidecar.DaemonConnectionRefusalReply, error) {
	return sidecarConnectionsCallBy(ctx, func(ctx context.Context, method string, params any, confirmed bool, result any) error {
		return sidecarCallApart(ctx, remote, method, params, confirmed, result)
	}, method, params, true, result)
}

// sidecarConnectionsCallApart, a refusal the error.
func actRemoteSidecarConnections(ctx context.Context, remote sidecarBackend, method string, params any, result any) error {
	refusal, err := sidecarConnectionsCallApart(ctx, remote, method, params, result)
	if err != nil {
		return err
	}
	if refusal != nil {
		return sidecarConnectionsRefused(refusal)
	}
	return nil
}

// The error of a refusal with nothing done, which the core's own error of it is found in.
func sidecarConnectionsRefused(refusal *sidecar.DaemonConnectionRefusalReply) error {
	if refusal.Refusal.Message != "" && refusal.Refusal.Code != sidecar.ComputeDisclosureCodeRequired {
		// a connected service's refusal, with the words for the person's screen
		return &sidecar.ServiceError{Code: sidecar.ServiceErrorCode(refusal.Refusal.Code), Message: refusal.Refusal.Message}
	}
	refused := &sidecarConnectionsRefusalError{code: refusal.Refusal.Code}
	switch refusal.Refusal.Code {
	case sidecar.ComputeDisclosureCodeRequired:
		// the id, version and summary the app shows before it asks again
		return &sidecar.DisclosureRequiredError{Id: refusal.Refusal.Disclosure, Version: refusal.Refusal.Version, Summary: refusal.Refusal.Summary}
	case sidecar.DaemonConnectionCodeNotEnrolled:
		refused.cause = sidecar.ErrSidecarNoIdentity
	case sidecar.DaemonConnectionCodeNotFound:
		refused.cause = sidecar.ErrConnectionNotFound
	case sidecar.DaemonConnectionCodeNotRevoked:
		refused.cause = sidecar.ErrConnectionNotRevoked
	case sidecar.DaemonConnectionCodeChanged:
		refused.cause = sidecar.ErrConnectionDisconnectChanged
	case sidecar.DaemonConnectionCodeDeclined:
		refused.cause = sidecar.ErrConnectDeclined
	}
	return refused
}

// Connect through the daemon, which lists the service's features where the request names none.
func (self *SidecarConnections) connectRemote(remote sidecarBackend, requestJson string, listener SidecarConnectListener) error {
	request, err := readSidecarConnectRequest(requestJson)
	if err != nil {
		return err
	}
	return self.signInRemote(remote, sidecar.DaemonMethodConnectionsConnect, &sidecar.DaemonConnectionConnectParams{
		Network: sidecarSupportNetwork(remote), Purpose: sidecar.ConnectPurposeNew, Service: request.Service, Features: request.Features,
		Label: request.Label, Egress: request.Egress}, listener)
}

// Disconnect through the daemon: the plan read, then carried out over the links it named.
func (self *SidecarConnections) disconnectRemote(remote sidecarBackend, label string) error {
	ctx, network := self.ctx(), sidecarSupportNetwork(remote)
	plan := &sidecar.ConnectionDisconnectPlan{}
	refusal, err := sidecarConnectionsCallInto(ctx, remote, sidecar.DaemonMethodConnectionsDisconnectPlan,
		&sidecar.DaemonConnectionLabelParams{Network: network, Label: label}, false, plan)
	if err != nil {
		return err
	}
	if refusal != nil {
		return sidecarConnectionsRefused(refusal)
	}
	linkRepoIds := []sidecar.Id{}
	for _, link := range plan.Links {
		linkRepoIds = append(linkRepoIds, link.RepoId)
	}
	return actRemoteSidecarConnections(ctx, remote, sidecar.DaemonMethodConnectionsDisconnect, &sidecar.DaemonConnectionDisconnectParams{
		Network: network, RepoId: plan.RepoId, LinkRepoIds: linkRepoIds}, &sidecar.ConnectionDisconnected{})
}

// A control session that runs a sign-in (sidecar_connections_daemon.go).
type sidecarConnectSignInChannel interface {
	connectSignIn(ctx context.Context, method string, params any, open func(page *sidecar.DaemonConnectionBrowser) error) (json.RawMessage, error)
}

// One sign-in through the daemon by method. Answers once the daemon sent its page, the listener then told once how it
// ended; a sign-in that ended before its page, refused by the network's policy or for want of a disclosure's
// acknowledgment, is the error, and the listener is told nothing.
func (self *SidecarConnections) signInRemote(remote sidecarBackend, method string, params any, listener SidecarConnectListener) error {
	host := self.host()
	if host == nil {
		return errSidecarConnectNoHost
	}
	dialer, ok := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ok {
		return ErrSidecarComputeNotBuilt
	}
	ctx := self.ctx()
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return sidecarSessionEndedErr(remote, err)
	}
	signIn, ok := channel.(sidecarConnectSignInChannel)
	if !ok {
		channel.close()
		return ErrSidecarComputeNotBuilt
	}
	begun, refused := make(chan struct{}), make(chan error, 1)
	go func() {
		defer channel.close()
		shown := false
		raw, err := signIn.connectSignIn(ctx, method, params, func(page *sidecar.DaemonConnectionBrowser) error {
			shown = true
			close(begun)
			encoded, err := json.Marshal(&sidecarConnectOpen{Url: page.Url, RedirectUri: page.RedirectUri, ExpiresAtMs: page.ExpiresAtMs, Pages: page.Pages})
			if err != nil {
				return err
			}
			// what the browser answers is the daemon's loopback's to read, never the app's
			if _, err := host.Open(string(encoded)); err != nil {
				return errSidecarConnectLeft
			}
			return nil
		})
		connected, refusal := &sidecar.DaemonConnectionConnected{}, (*sidecar.DaemonConnectionRefusalReply)(nil)
		if err == nil {
			refusal, err = readSidecarConnectionsReply(raw, connected)
		}
		if !shown && (err != nil || refusal != nil) {
			var control *sidecarControlError
			switch {
			case err == nil:
				err = sidecarConnectionsRefused(refusal)
			case !errors.As(err, &control) && !errors.Is(err, sidecar.ErrConnectRedirect):
				// neither the daemon's refusal nor a page that does not read: the session ended (sidecarCallApart)
				err = sidecarSessionEndedErr(remote, err)
			}
			refused <- err
			return
		}
		if listener != nil {
			reply := sidecarConnectReply(connected, err)
			if refusal != nil {
				// the daemon's refusal as it named it
				if data, err := json.Marshal(refusal); err == nil {
					reply = string(data)
				}
			}
			listener.ConnectEnded(reply)
		}
		if !shown {
			refused <- nil
		}
	}()
	select {
	case <-begun:
		return nil
	case err := <-refused:
		return err
	}
}
