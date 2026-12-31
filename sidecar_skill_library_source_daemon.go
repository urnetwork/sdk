//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

package sdk

// sidecar_skill_library_source_daemon.go -- the skills and the report of missing
// commands of the ur daemon that this app stands on, by the daemon's methods
// skills.* and bash.missing.*, which answer the core's own types.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type sidecarSkillLibraryDaemon struct {
	remote sidecarBackend
}

// nil where there is no daemon.
func newSidecarSkillLibraryDaemon(remote sidecarBackend) sidecarSkillLibraryCore {
	if remote == nil {
		return nil
	}
	return &sidecarSkillLibraryDaemon{remote: remote}
}

// Why the daemon did not answer, as the core's own error where it is one of them.
func sidecarSkillLibraryDaemonError(err error) error {
	if err := sidecarRemoteError(err); errors.Is(err, errSidecarRemoteNoMethod) {
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewUpdateRequired, cause: err}
	}
	err = sidecarRemoteKnown(err, sidecar.ErrSkillsUnavailable, sidecar.ErrSkillAbsent, sidecar.ErrSkillOwned, sidecar.ErrSidecarStoreAbsent,
		sidecar.ErrSkillsPersonOnly, sidecar.ErrMissingCommandsPersonOnly)
	if errors.Is(err, sidecar.ErrSkillsPersonOnly) || errors.Is(err, sidecar.ErrMissingCommandsPersonOnly) {
		// the daemon takes an app that an agent started for the agent
		return &sidecarReadError{id: SidecarSkillLibraryErrorNotAllowed, cause: err}
	}
	return err
}

// Asks for one of the two pages. confirmed is for what the daemon does at a person's
// word alone.
func sidecarSkillLibraryDaemonCall[T any](ctx context.Context, remote sidecarBackend, method string, confirmed bool, paramsOf func(network string) any) (*T, error) {
	answer, err := sidecarDaemonCall[T](ctx, remote, method, confirmed, paramsOf)
	return answer, sidecarSkillLibraryDaemonError(err)
}

func sidecarSkillLibraryParams(network string, runId sidecar.Id, on bool) *sidecar.DaemonSkillsLibraryParams {
	params := &sidecar.DaemonSkillsLibraryParams{Network: network, On: on}
	if params.Default = runId == (sidecar.Id{}); !params.Default {
		params.Run = runId.String()
	}
	return params
}

func (self *sidecarSkillLibraryDaemon) View(ctx context.Context, runId sidecar.Id) (*sidecar.SkillsView, error) {
	return sidecarSkillLibraryDaemonCall[sidecar.SkillsView](ctx, self.remote, sidecar.DaemonMethodSkillsStatus, false, func(network string) any {
		return sidecarSkillLibraryParams(network, runId, false)
	})
}

func (self *sidecarSkillLibraryDaemon) SetLibrary(ctx context.Context, runId sidecar.Id, on bool) error {
	_, err := sidecarSkillLibraryDaemonCall[sidecar.SkillsView](ctx, self.remote, sidecar.DaemonMethodSkillsLibrary, false, func(network string) any {
		return sidecarSkillLibraryParams(network, runId, on)
	})
	return err
}

func (self *sidecarSkillLibraryDaemon) FindInLibrary(ctx context.Context, needed string, count int) ([]*sidecar.SkillFound, error) {
	reply, err := sidecarSkillLibraryDaemonCall[sidecar.DaemonSkillsFindReply](ctx, self.remote, sidecar.DaemonMethodSkillsFind, false, func(network string) any {
		return &sidecar.DaemonSkillsFindParams{Network: network, Needed: needed, Count: count, Library: true}
	})
	if err != nil {
		return nil, err
	}
	return reply.Found, nil
}

func (self *sidecarSkillLibraryDaemon) Get(ctx context.Context, name string) error {
	_, err := sidecarSkillLibraryDaemonCall[sidecar.SkillFound](ctx, self.remote, sidecar.DaemonMethodSkillsGet, true, func(network string) any {
		return &sidecar.DaemonSkillsNameParams{Network: network, Name: name}
	})
	return err
}

func (self *sidecarSkillLibraryDaemon) SetKept(ctx context.Context, kept bool) error {
	_, err := sidecarSkillLibraryDaemonCall[sidecar.SkillsView](ctx, self.remote, sidecar.DaemonMethodSkillsKeep, false, func(network string) any {
		return &sidecar.DaemonSkillsKeepParams{Network: network, Kept: kept}
	})
	return err
}

// Update waits for the download, on a session of its own: the shared one would answer
// nothing else meanwhile, and ends too early.
func (self *sidecarSkillLibraryDaemon) Update(ctx context.Context) error {
	params := sidecarSkillLibraryParams(sidecarBackendNetwork(self.remote), sidecar.Id{}, false)
	return sidecarSkillLibraryDaemonError(sidecarCallApart(ctx, self.remote, sidecar.DaemonMethodSkillsUpdate, params, false, &sidecar.SkillsView{}))
}

func (self *sidecarSkillLibraryDaemon) Remove(ctx context.Context, name string) error {
	_, err := sidecarSkillLibraryDaemonCall[sidecar.SkillFound](ctx, self.remote, sidecar.DaemonMethodSkillsRemove, true, func(network string) any {
		return &sidecar.DaemonSkillsNameParams{Network: network, Name: name}
	})
	return err
}

func (self *sidecarSkillLibraryDaemon) Missing(ctx context.Context) (*sidecar.MissingCommandsView, error) {
	return sidecarSkillLibraryDaemonCall[sidecar.MissingCommandsView](ctx, self.remote, sidecar.DaemonMethodBashMissingShow, false, func(network string) any {
		return &sidecar.DaemonBashMissingParams{Network: network}
	})
}

func (self *sidecarSkillLibraryDaemon) SetMissing(ctx context.Context, on bool) error {
	_, err := sidecarSkillLibraryDaemonCall[sidecar.MissingCommandsView](ctx, self.remote, sidecar.DaemonMethodBashMissingSet, false, func(network string) any {
		return &sidecar.DaemonBashMissingParams{Network: network, On: on}
	})
	return err
}
