//go:build !ios_extension && js && !sidecar_page

// sdk.wasm links no core, and its Sidecar answers no badges, areas or storage: the shell draws no count and no bar.

package sdk

import "context"

func newSidecarShellOwner(owner *Sidecar) sidecarShellOwner {
	return sidecarShellNoOwner{}
}

// No storage is here to name.
func sidecarShellNames(owner *Sidecar, api *Api) {
}

type sidecarShellNoOwner struct{}

// See sidecarShellOwner.
func (self sidecarShellNoOwner) listen(changed sidecarShellChanged) []Sub {
	return nil
}

// See sidecarShellOwner: this build hears of no agent and no mail, so both icons are still.
func (self sidecarShellNoOwner) listenWorking(changed sidecarShellWorkingChanged) Sub {
	return newSub(func() {})
}

// See sidecarShellOwner.
func (self sidecarShellNoOwner) unread(ctx context.Context) (sidecarShellUnread, error) {
	return sidecarShellUnread{}, nil
}

// See sidecarShellOwner.
func (self sidecarShellNoOwner) areas(ctx context.Context) ([]SidecarShellArea, error) {
	return nil, nil
}

// See sidecarShellOwner.
func (self sidecarShellNoOwner) bar(ctx context.Context) (sidecarShellBarState, bool) {
	return sidecarShellBarState{}, false
}

// See sidecarShellOwner.
func (self sidecarShellNoOwner) sync(ctx context.Context) (SidecarShellSync, bool) {
	return SidecarShellSync{}, false
}

// See sidecarShellOwner: the small page has no storage of its own. Account > Storage opens the page there.
func (self sidecarShellNoOwner) joinOpens() bool {
	return false
}

// See sidecarShellOwner.
func (self sidecarShellNoOwner) warning() string {
	return SidecarShellWarningNone
}

// See sidecarShellOwner: the core is in the page's Worker, which answers it (sidecar_update.go).
func (self sidecarShellNoOwner) standing(ctx context.Context) (sidecarShellStanding, error) {
	return sidecarShellStanding{}, nil
}
