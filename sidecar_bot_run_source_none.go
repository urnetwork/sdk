//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_bot_run_source_none.go -- ur.io's page Worker has no harness yet, so the run says that it is not available.

import (
	"context"
)

// See sidecarBotRunSource.
type sidecarBotRunNoSource struct{}

// See the native build's. There is no harness here to open.
func (self *Sidecar) OpenBotRunViewController(api *Api, workspaceDirectory string, mobile bool) *SidecarBotRunViewController {
	return newSidecarBotRunViewController(self.ctx, &sidecarBotRunNoSource{}, newSidecarViewMember(self, api), defaultSidecarBotRunSettings())
}

func (self *sidecarBotRunNoSource) unavailable() error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarBotRunNoSource) open(ctx context.Context) error { return self.unavailable() }

func (self *sidecarBotRunNoSource) setForeground(foreground bool) {}

func (self *sidecarBotRunNoSource) follow(ctx context.Context, watch *sidecarBotRunWatch) {}

func (self *sidecarBotRunNoSource) agents(ctx context.Context) ([]*sidecarBotRunAgent, error) {
	return nil, self.unavailable()
}

func (self *sidecarBotRunNoSource) models(ctx context.Context) (*sidecarBotRunModels, error) {
	return nil, self.unavailable()
}

func (self *sidecarBotRunNoSource) activity(ctx context.Context) (*sidecarBotRunActivity, error) {
	return nil, self.unavailable()
}

func (self *sidecarBotRunNoSource) balance(ctx context.Context) (int64, error) {
	return 0, self.unavailable()
}

func (self *sidecarBotRunNoSource) firstPass(ctx context.Context, agentId string, runId string) (bool, error) {
	return false, self.unavailable()
}

func (self *sidecarBotRunNoSource) start(ctx context.Context, spec *sidecarBotRunSpec, text string) (string, error) {
	return "", self.unavailable()
}

func (self *sidecarBotRunNoSource) send(ctx context.Context, agentId string, mode string, text string) error {
	return self.unavailable()
}

func (self *sidecarBotRunNoSource) stop(ctx context.Context, agentId string) error {
	return self.unavailable()
}

func (self *sidecarBotRunNoSource) switchCost(ctx context.Context, agentId string, model string) (*sidecarBotRunSwitch, error) {
	return nil, self.unavailable()
}

func (self *sidecarBotRunNoSource) setModel(ctx context.Context, agentId string, model string) error {
	return self.unavailable()
}

func (self *sidecarBotRunNoSource) compact(ctx context.Context, agentId string, focus string) error {
	return self.unavailable()
}
