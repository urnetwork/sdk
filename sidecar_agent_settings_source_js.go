//go:build !ios_extension && js

package sdk

// sidecar_agent_settings_source_js.go -- the browser's build can't change these
// settings yet, and watches no folder: the page says so.

import (
	"context"
)

type sidecarAgentSettingsJsSource struct {
	owner *Sidecar
}

func newSidecarAgentSettingsSource(owner *Sidecar, api *Api) sidecarAgentSettingsSource {
	return &sidecarAgentSettingsJsSource{owner: owner}
}

var errSidecarAgentSettingsJs = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarAgentSettingsJsSource) current() bool {
	return self.owner.ctx.Err() == nil
}

func (self *sidecarAgentSettingsJsSource) defaults(ctx context.Context) (*sidecarAgentDefaults, error) {
	return nil, errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) digest(ctx context.Context) (*sidecarAgentDigest, error) {
	return nil, errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) approvals(ctx context.Context) ([]sidecarAgentApproval, error) {
	return nil, errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) folders(ctx context.Context) ([]sidecarAgentFolder, error) {
	return nil, errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) setParallel(ctx context.Context, vault string, before sidecarAgentParallel, next sidecarAgentParallel) error {
	return errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) setDeadlines(ctx context.Context, vault string, before sidecarAgentDeadlines, next sidecarAgentDeadlines) error {
	return errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) setDigest(ctx context.Context, before sidecarAgentDigest, next sidecarAgentDigest) error {
	return errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) revoke(ctx context.Context, approval sidecarAgentApproval) error {
	return errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) addFolder(ctx context.Context, before []string, path string) error {
	return errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) removeFolder(ctx context.Context, before []string, path string) error {
	return errSidecarAgentSettingsJs
}

func (self *sidecarAgentSettingsJsSource) listen(told func(digest *sidecarAgentDigest, err error)) Sub {
	told(nil, errSidecarAgentSettingsJs)
	return newSub(func() {})
}
