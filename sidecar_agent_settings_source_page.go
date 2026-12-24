//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agent_settings_source_page.go -- Settings > Agents over the core of ur.io's page Worker. What is left open,
// with its digest, its folders and its standing approvals, is a daemon's (sidecar_threads.go), and a page has none.

import (
	"context"
	"encoding/json"
)

// Bound to the network the Sidecar was enrolled in when the page opened.
type sidecarAgentSettingsPageSource struct {
	*sidecarNetworkMember
}

func newSidecarAgentSettingsSource(owner *Sidecar, api *Api) sidecarAgentSettingsSource {
	return &sidecarAgentSettingsPageSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api)}
}

var errSidecarAgentSettingsNotHere = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarAgentSettingsPageSource) defaults(ctx context.Context) (*sidecarAgentDefaults, error) {
	if self.core == nil {
		return nil, errSidecarAgentSettingsNotHere
	}
	held, err := self.core.HarnessInstructions(ctx)
	if err != nil {
		return nil, sidecarHarnessMemoryError(err)
	}
	word, err := json.Marshal(held)
	if err != nil {
		return nil, err
	}
	return sidecarAgentDefaultsOf(string(word))
}

// The controller asks for neither while this build only reads them (sidecarMemberFilesReadOnly).
func (self *sidecarAgentSettingsPageSource) setParallel(ctx context.Context, vault string, before sidecarAgentParallel, next sidecarAgentParallel) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) setDeadlines(ctx context.Context, vault string, before sidecarAgentDeadlines, next sidecarAgentDeadlines) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) digest(ctx context.Context) (*sidecarAgentDigest, error) {
	return nil, errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) setDigest(ctx context.Context, before sidecarAgentDigest, next sidecarAgentDigest) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) approvals(ctx context.Context) ([]sidecarAgentApproval, error) {
	return nil, errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) revoke(ctx context.Context, approval sidecarAgentApproval) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) folders(ctx context.Context) ([]sidecarAgentFolder, error) {
	return nil, errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) addFolder(ctx context.Context, before []string, path string) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) removeFolder(ctx context.Context, before []string, path string) error {
	return errSidecarAgentSettingsNotHere
}

func (self *sidecarAgentSettingsPageSource) listen(told func(digest *sidecarAgentDigest, err error)) Sub {
	told(nil, errSidecarAgentSettingsNotHere)
	return newSub(func() {})
}
