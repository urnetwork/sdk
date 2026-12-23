//go:build !ios_extension && !js

package sdk

// sidecar_agent_settings_source.go -- Settings > Agents over the member's
// harness config and what is left open, in process or through the daemon
// (sidecar_harness_deadline.go, sidecar_threads.go).

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/urnetwork/sidecar"
)

// Bound to the network the Sidecar was enrolled in when the page opened.
type sidecarAgentSettingsCoreSource struct {
	*sidecarNetworkMember
	preferences *SidecarHarnessPreferences
	threads     *SidecarThreads
}

func newSidecarAgentSettingsSource(owner *Sidecar, api *Api) sidecarAgentSettingsSource {
	return &sidecarAgentSettingsCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api), preferences: owner.HarnessPreferences(), threads: owner.Threads()}
}

func (self *sidecarAgentSettingsCoreSource) defaults(ctx context.Context) (*sidecarAgentDefaults, error) {
	word, err := self.preferences.Instructions()
	if err != nil {
		return nil, sidecarAgentSettingsReadError(err)
	}
	return sidecarAgentDefaultsOf(word)
}

// The defaults as the core gives them. A group with a choice or a field that
// this build does not know is not shown, so that saving another one does not
// write over it.
func sidecarAgentDefaultsOf(word string) (*sidecarAgentDefaults, error) {
	view := &struct {
		Text      string          `json:"text"`
		Vault     sidecar.Id      `json:"vault"`
		ChangedAt time.Time       `json:"changed_at"`
		Parallel  json.RawMessage `json:"parallel"`
		Deadline  json.RawMessage `json:"deadline"`
	}{}
	if err := json.Unmarshal([]byte(word), view); err != nil {
		return nil, err
	}
	defaults := &sidecarAgentDefaults{
		vault: view.Vault.String(), writable: view.Vault != sidecar.Id{}, instructionsByteCount: len(view.Text), instructionsChangedTime: view.ChangedAt,
	}
	parallel := &sidecar.HarnessParallelDefaults{}
	if sidecarAgentGroupOf(view.Parallel, parallel, "hedge", "when_busy") {
		if shown := (sidecarAgentParallel{hedge: string(parallel.Hedge), whenBusy: string(parallel.WhenBusy)}); shown.valid() {
			defaults.parallel = &shown
		}
	}
	deadline := &sidecar.HarnessDeadlineDefaults{}
	if sidecarAgentGroupOf(view.Deadline, deadline, "default_minutes", "proposal_cap_minutes", "notify_first_pass") {
		shown := sidecarAgentDeadlines{defaultMinutes: deadline.DefaultMinutes, proposalCapMinutes: deadline.ProposalCapMinutes, notifyFirstPass: deadline.NotifyFirstPass}
		if shown.valid() {
			defaults.deadlines = &shown
		}
	}
	return defaults, nil
}

// Reads a group that has exactly these fields, each with a value.
func sidecarAgentGroupOf(word json.RawMessage, group any, names ...string) bool {
	fields := map[string]json.RawMessage{}
	if len(word) == 0 || json.Unmarshal(word, &fields) != nil || len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		if field, ok := fields[name]; !ok || string(field) == "null" {
			return false
		}
	}
	return json.Unmarshal(word, group) == nil
}

func (self *sidecarAgentSettingsCoreSource) setParallel(ctx context.Context, vault string, before sidecarAgentParallel, next sidecarAgentParallel) error {
	words, err := sidecarAgentJsonOf(before.core(), next.core())
	if err != nil {
		return err
	}
	return sidecarAgentSettingsWriteError(self.preferences.SetParallelDefaults(vault, words[0], words[1], true))
}

func (self sidecarAgentParallel) core() sidecar.HarnessParallelDefaults {
	return sidecar.HarnessParallelDefaults{Hedge: sidecar.HarnessHedge(self.hedge), WhenBusy: sidecar.HarnessWhenBusy(self.whenBusy)}
}

func (self *sidecarAgentSettingsCoreSource) setDeadlines(ctx context.Context, vault string, before sidecarAgentDeadlines, next sidecarAgentDeadlines) error {
	words, err := sidecarAgentJsonOf(before.core(), next.core())
	if err != nil {
		return err
	}
	return sidecarAgentSettingsWriteError(self.preferences.SetDeadlineDefaults(vault, words[0], words[1], true))
}

func (self sidecarAgentDeadlines) core() sidecar.HarnessDeadlineDefaults {
	return sidecar.HarnessDeadlineDefaults{DefaultMinutes: self.defaultMinutes, ProposalCapMinutes: self.proposalCapMinutes, NotifyFirstPass: self.notifyFirstPass}
}

func sidecarAgentJsonOf(values ...any) ([]string, error) {
	words := []string{}
	for _, value := range values {
		word, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		words = append(words, string(word))
	}
	return words, nil
}

func (self *sidecarAgentSettingsCoreSource) digest(ctx context.Context) (*sidecarAgentDigest, error) {
	word, err := self.threads.request(ctx, sidecar.ThreadDaemonList, &sidecar.ThreadDaemonParams{}, false)
	if err != nil {
		return nil, sidecarAgentSettingsReadError(err)
	}
	return sidecarAgentDigestOf(word)
}

// The digest of a whole review of what is left open.
func sidecarAgentDigestOf(word string) (*sidecarAgentDigest, error) {
	if sidecarThreadCursor(word) == "" {
		return nil, errSidecarThreadsUnavailable
	}
	view := &struct {
		Weekly json.RawMessage `json:"weekly"`
	}{}
	if err := json.Unmarshal([]byte(word), view); err != nil {
		return nil, err
	}
	digest := &sidecarAgentDigest{}
	if len(view.Weekly) == 0 {
		return digest, nil
	}
	weekly := &sidecar.ThreadWeekly{}
	if !sidecarAgentGroupOf(view.Weekly, weekly, "day", "hour", "minute") {
		return nil, errSidecarThreadsUnavailable
	}
	*digest = sidecarAgentDigest{on: true, day: int(weekly.Day), hour: weekly.Hour, minute: weekly.Minute}
	if !digest.valid() {
		return nil, errSidecarThreadsUnavailable
	}
	return digest, nil
}

func (self *sidecarAgentSettingsCoreSource) setDigest(ctx context.Context, before sidecarAgentDigest, next sidecarAgentDigest) error {
	if now, err := self.digest(ctx); err != nil {
		return err
	} else if *now != before {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	params := &sidecar.ThreadDaemonParams{}
	if next.on {
		params.Weekly = &sidecar.ThreadWeekly{Day: time.Weekday(next.day), Hour: next.hour, Minute: next.minute}
	}
	_, err := self.threads.request(ctx, sidecar.ThreadDaemonWeekly, params, true)
	return sidecarAgentSettingsWriteError(err)
}

func (self *sidecarAgentSettingsCoreSource) approvals(ctx context.Context) ([]sidecarAgentApproval, error) {
	word, err := self.threads.request(ctx, sidecar.ThreadDaemonPolicies, &sidecar.ThreadDaemonParams{}, false)
	if err != nil {
		return nil, sidecarAgentSettingsReadError(err)
	}
	return sidecarAgentApprovalsOf(word)
}

// The approvals of a whole answer: one that this build can't read would be one
// that nobody sees.
func sidecarAgentApprovalsOf(word string) ([]sidecarAgentApproval, error) {
	rows := []json.RawMessage{}
	if err := json.Unmarshal([]byte(word), &rows); err != nil {
		return nil, err
	}
	approvals := []sidecarAgentApproval{}
	for _, row := range rows {
		policy := &sidecar.ThreadFinishPolicy{}
		if !sidecarAgentGroupOf(row, policy, "repository", "target", "remote", "destination", "practice", "standing") {
			return nil, errSidecarThreadsUnavailable
		}
		approval := sidecarAgentApproval{
			repository: policy.Repository, target: policy.Target, remote: policy.Remote, destination: policy.Destination,
			practice: policy.Practice, standing: policy.Standing,
		}
		for _, name := range []string{approval.repository, approval.target, approval.remote, approval.destination} {
			if strings.TrimSpace(name) == "" || strings.ContainsFunc(name, unicode.IsControl) {
				return nil, errSidecarThreadsUnavailable
			}
		}
		if approval.practice != "merge" && approval.practice != "pull_request" || slices.Contains(approvals, approval) {
			return nil, errSidecarThreadsUnavailable
		}
		approvals = append(approvals, approval)
	}
	return approvals, nil
}

func (self *sidecarAgentSettingsCoreSource) revoke(ctx context.Context, approval sidecarAgentApproval) error {
	now, err := self.approvals(ctx)
	if err != nil {
		return err
	}
	if !approval.standing || !slices.Contains(now, approval) {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	_, err = self.threads.request(ctx, sidecar.ThreadDaemonRevoke, &sidecar.ThreadDaemonParams{Policy: &sidecar.ThreadFinishPolicy{
		Repository: approval.repository, Target: approval.target, Remote: approval.remote, Destination: approval.destination,
		Practice: approval.practice, Standing: true,
	}}, true)
	return sidecarAgentSettingsWriteError(err)
}

// The folders with how far their indexes are, of one set of registrations: when
// it changed on the way, no count is shown with another's folder.
func (self *sidecarAgentSettingsCoreSource) folders(ctx context.Context) ([]sidecarAgentFolder, error) {
	return sidecarAgentFoldersOf(func() ([]string, error) {
		return self.paths(ctx)
	}, func() ([]sidecar.ThreadFolderCoverage, error) {
		return self.threads.folderCoverage(ctx)
	})
}

func (self *sidecarAgentSettingsCoreSource) paths(ctx context.Context) ([]string, error) {
	word, err := self.threads.request(ctx, sidecar.ThreadDaemonFolders, &sidecar.ThreadDaemonParams{}, false)
	if err != nil {
		return nil, sidecarAgentSettingsReadError(err)
	}
	return sidecarAgentPathsOf(word)
}

func sidecarAgentPathsOf(word string) ([]string, error) {
	paths := []string{}
	if err := json.Unmarshal([]byte(word), &paths); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] || !sidecarAgentPathShown(path) {
			return nil, errSidecarThreadsUnavailable
		}
		seen[path] = true
	}
	return paths, nil
}

// Whether a path is one folder, written as this device writes it, and no disk's
// root.
func sidecarAgentPathShown(path string) bool {
	return !strings.ContainsFunc(path, unicode.IsControl) && filepath.IsAbs(path) && filepath.Clean(path) == path && filepath.Dir(path) != path
}

func sidecarAgentFoldersOf(readPaths func() ([]string, error), readCoverage func() ([]sidecar.ThreadFolderCoverage, error)) ([]sidecarAgentFolder, error) {
	paths, err := readPaths()
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	covered := map[string]sidecarAgentFolder{}
	if rows, err := readCoverage(); err == nil && len(rows) == len(paths) {
		for _, row := range rows {
			folder := sidecarAgentFolder{path: row.Path, state: row.State, warning: row.Warning}
			if row.State == SidecarAgentFolderReady {
				folder.fileCount, folder.repositoryCount = int64(*row.Files), int64(*row.Repositories)
			}
			covered[row.Path] = folder
		}
	}
	folders := []sidecarAgentFolder{}
	for _, path := range paths {
		folder, ok := covered[path]
		if !ok {
			// a row of a folder that is not watched proves nothing of the rest
			folders = folders[:0]
			for _, path := range paths {
				folders = append(folders, sidecarAgentFolder{path: path, state: SidecarAgentFolderUnavailable})
			}
			break
		}
		folders = append(folders, folder)
	}
	if now, err := readPaths(); err != nil {
		return nil, err
	} else if !slices.Equal(now, paths) {
		return nil, errSidecarThreadsUnavailable
	}
	return folders, nil
}

func (self *sidecarAgentSettingsCoreSource) addFolder(ctx context.Context, before []string, path string) error {
	if !sidecarAgentPathShown(path) {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorFolder}
	}
	return self.setFolder(ctx, before, path, false)
}

func (self *sidecarAgentSettingsCoreSource) removeFolder(ctx context.Context, before []string, path string) error {
	return self.setFolder(ctx, before, path, true)
}

func (self *sidecarAgentSettingsCoreSource) setFolder(ctx context.Context, before []string, path string, remove bool) error {
	now, err := self.paths(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(now, before) || slices.Contains(now, path) != remove {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	_, err = self.threads.request(ctx, sidecar.ThreadDaemonFolder, &sidecar.ThreadDaemonParams{Folder: path, Remove: remove}, true)
	return sidecarAgentSettingsWriteError(err)
}

// Whether err is told, or a daemon's answer in its words.
func sidecarControlErrorIs(err error, told error) bool {
	var control *sidecarControlError
	return errors.Is(err, told) || errors.As(err, &control) && control.Message == told.Error()
}

func sidecarAgentSettingsReadError(err error) error {
	switch {
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	case errors.Is(err, errSidecarHarnessNoCore):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case sidecarControlErrorIs(err, sidecar.ErrHarnessPersonOnly), sidecarControlErrorIs(err, sidecar.ErrHarnessConfigRefused):
		return &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return err
}

func sidecarAgentSettingsWriteError(err error) error {
	switch {
	case err == nil:
		return nil
	case sidecarControlErrorIs(err, sidecar.ErrHarnessInstructionsChanged), sidecarControlErrorIs(err, sidecar.ErrHarnessConfigConflict):
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	case sidecarControlErrorIs(err, sidecar.ErrThreadFolderRefused):
		return &sidecarAgentSettingsError{id: SidecarAgentErrorFolder}
	}
	return err
}

func (self *sidecarAgentSettingsCoreSource) listen(told func(digest *sidecarAgentDigest, err error)) Sub {
	return self.threads.AddListener(&sidecarAgentSettingsListening{told: told})
}

type sidecarAgentSettingsListening struct {
	told func(digest *sidecarAgentDigest, err error)
}

func (self *sidecarAgentSettingsListening) OnChange(reviewJson string) {
	digest, err := sidecarAgentDigestOf(reviewJson)
	self.told(digest, err)
}
