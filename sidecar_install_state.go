//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_install_state.go -- whether a template, a skill or an import can be
// installed at all (DESIGN-UI T51, T54 to T59, D-UI-131). A template runs in the
// enclave of the person's own agents. A skill and an import need an enclave of their
// own, on a signed image that says it can hold one.
//
//   - The core says so, for its own device, or the daemon for the one it holds. No app
//     decides it, and it goes away without a change in any app.
//   - The lists stay readable. Where the review stands, an app shows the one sentence
//     that it isn't available yet: no form, no price, no button.
//   - What the core refuses for the same reason has the same word, so nobody is told
//     to check what they typed.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// InstallState of the templates' and the skills' snapshots. "" is one that nothing
// known stands in the way of. Keep it untyped so gomobile exports it on every app
// platform.
const SidecarInstallNotYet = "not_yet"

// Where a screen reads its install state, off the view's goroutine.
type sidecarInstallSource interface {
	installState(ctx context.Context) (string, error)
}

// Reads the install state inside a screen's own read, before what it lists: it is in
// the state by the time the read is, also of a list that can't be read. "" for one that
// could not be asked for: then the review says what is wrong.
func readSidecarInstallState[S any](ctx context.Context, view *sidecarView[S], source sidecarInstallSource, set func(state *S, installState string)) string {
	installState, err := source.installState(ctx)
	if err != nil {
		return ""
	}
	view.do(func() {
		if view.checkMember() {
			view.change(func(state *S) {
				set(state, installState)
			})
		}
	})
	return installState
}

// What the core says of itself, or the daemon of the device it holds.
func (self *SidecarPrograms) enclaveProvider(ctx context.Context) (*sidecar.EnclaveProviderAnswer, error) {
	if local := self.args.local; local != nil {
		return local.EnclaveProvider(), nil
	}
	remote := self.args.remote
	if remote == nil {
		return nil, errSidecarProgramsNoCore
	}
	answer := &sidecar.EnclaveProviderAnswer{}
	err := remote.call(ctx, sidecar.DaemonMethodEnclaveProvider, &sidecar.EnclaveProviderParams{Network: sidecarSupportNetwork(remote)}, false, answer)
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
		// a daemon from before the question installs neither
		return &sidecar.EnclaveProviderAnswer{None: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return answer, nil
}

// See SidecarInstallNotYet: of a template. An older daemon doesn't say that it installs one, and doesn't.
func (self *SidecarPrograms) templateInstallState(ctx context.Context) (string, error) {
	provider, err := self.enclaveProvider(ctx)
	if err != nil || provider.Templates {
		return "", err
	}
	return SidecarInstallNotYet, nil
}

// See SidecarInstallNotYet: of a skill, a pack or a file. Somebody who provides enclaves
// may still have no image that holds one, and an older daemon doesn't say that it has.
func (self *SidecarPrograms) importInstallState(ctx context.Context) (string, error) {
	provider, err := self.enclaveProvider(ctx)
	if err != nil || provider.Imports {
		return "", err
	}
	return SidecarInstallNotYet, nil
}

// The core has no enclave for a template or an import. A daemon's refusal is its text.
func isSidecarInstallUnavailable(err error) bool {
	var refusal *sidecarControlError
	isRefusal := errors.As(err, &refusal)
	return slices.ContainsFunc([]error{sidecar.ErrProgramTemplateUnavailable, sidecar.ErrProgramImportUnavailable}, func(unavailable error) bool {
		return errors.Is(err, unavailable) || isRefusal && strings.Contains(refusal.Message, unavailable.Error())
	})
}

// The answer of a review, or with isAct of an act, that needs an enclave. Where
// readState says that one can be had, an act that failed so may have begun: its error
// stays as it is.
func sidecarInstallAnswer(
	ctx context.Context,
	readState func(ctx context.Context) (string, error),
	isAct bool,
	encoded string,
	err error,
) ([]byte, error) {
	if err == nil || !isSidecarInstallUnavailable(err) {
		return sidecarProgramsAnswer(encoded, err)
	}
	if installState, stateErr := readState(ctx); stateErr == nil && installState != "" {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: installState}
	}
	if isAct {
		return nil, err
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}
