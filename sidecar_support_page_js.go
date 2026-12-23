//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_support_page_js.go -- what Support has in ur.io's page Worker in place
// of an app's device and its log. No device signs a person in there: the Worker
// opened its core for the one member, whom the core holds to its signed
// admission and its sealed store, as it does for a daemon with no app attached.

import (
	"github.com/urnetwork/sidecar"
)

type sidecarSupportAccountStamp struct {
	network string
	member  sidecar.Id
}

// Never made: see captureReadingAccount.
type sidecarSupportAccount struct {
	stamp sidecarSupportAccountStamp
}

func (self *SidecarSupport) captureReadingAccount() (*sidecarSupportAccount, error) {
	return nil, nil
}

func (self *sidecarSupportAccount) withDevice(use func() error) error {
	return use()
}

func (self *sidecarSupportAccount) withCurrent(use func() error) error {
	return use()
}

func (self *sidecarSupportAccount) withCurrentAtDevice(use func() error) error {
	return use()
}

func (self *Sidecar) withoutDeviceWithLock(commit func() error) error {
	return commit()
}

// Never made: a page only writes its log, so no message carries it
// (DESIGN-COMPUTE.md 28.7).
type sidecarSupportLog struct{}

func (self *sidecarSupportLog) countWake(taken bool) {
}

func (self *sidecarSupportLog) bundle() (*sidecar.SupportLogBundle, error) {
	return nil, errSidecarViewUnavailable
}
