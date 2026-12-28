//go:build !ios_extension && !js && !sidecar_http && ((ios && !macos) || android)

// Phones have no daemon (sidecar_remote_dial_mobile.go): the hold is unavailable, unsupported, and starts nothing.

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarDaemonPhone struct{}

func newSidecarDaemonHost() sidecarDaemonHost {
	return &sidecarDaemonPhone{}
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) version() string {
	return sidecar.Version
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) reasonOf(err error) (string, string) {
	return SidecarDaemonReasonUnsupported, ""
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) unlockErrorOf(err error) string {
	return SidecarDaemonErrorFailed
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) canStart() bool {
	return false
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) hasInApp() bool {
	return false
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) isInApp() bool {
	return false
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error {
	return errSidecarRemoteUnsupported
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) stopInApp(ctx context.Context) bool {
	return true
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) keepsNetwork(instance string, networkId sidecar.Id) (bool, error) {
	return false, nil
}

// See sidecarDaemonHost. A phone's is its SidecarAppHost's.
func (self *sidecarDaemonPhone) left(instance string) (sidecar.SidecarStateLeft, error) {
	return sidecar.SidecarStateLeft{}, nil
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) eraseLeft(ctx context.Context, instance string, networkIds []sidecar.Id) error {
	return nil
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) findUr(urPath string) (string, string) {
	return "", ""
}

// See sidecarDaemonHost.
func (self *sidecarDaemonPhone) runUr(ctx context.Context, path string, args []string) (*sidecarDaemonUrAnswer, error) {
	return nil, errSidecarRemoteUnsupported
}
