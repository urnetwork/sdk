//go:build !ios_extension && !js

// Left open (DESIGN-COMPUTE §36.11–36.15). A network's apps read the same review from a local
// Harness or its paired daemon. A confirmation applies only to an identical choice and preview.
// No thread words, folder paths or answers are kept in app settings by this controller.
package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The active network's controller. All JSON values are gomobile-safe strings. Returned titles,
// paths, questions, reasons and answers are untrusted display text.
type SidecarThreads struct {
	ctx    context.Context
	cancel context.CancelFunc
	remote sidecarBackend
	local  func() (*sidecar.Harness, error)
	poll   time.Duration
}

// A complete replacement review. An empty string indicates an unavailable source and clears stale rows.
// The caller removes the subscription before switching networks.
type SidecarThreadsListener interface {
	OnChange(reviewJson string)
}

var errSidecarThreadsRequest = errors.New("invalid thread request")

// The per-network cancellation releases listeners before local teardown.
func newSidecarThreads(args *sidecarComputeArgs) *SidecarThreads {
	parent := args.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	self := &SidecarThreads{ctx: ctx, cancel: cancel, remote: args.remote, poll: defaultSidecarProgramsSettings().ChangeCheckInterval}
	if args.local != nil {
		self.local = args.local.Harness
	}
	return self
}

// Cancel active reads and refuse subsequent choices through old handles.
func (self *SidecarThreads) close() { self.cancel() }

// Require each mandatory count and flag in its wire spelling, even for an empty review.
// Choices remain shallow and reject null anywhere. Reviews include nested options and
// paths. Both reject duplicate keys, including in untrusted row content.
func sidecarThreadFields(raw string, review bool) error {
	required := map[string]bool{}
	if review {
		for _, key := range []string{"cursor", "questions", "work", "problems", "amber", "groups"} {
			required[key] = true
		}
	}
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") || !utf8.ValidString(raw) {
		return errSidecarThreadsRequest
	}
	reader := json.NewDecoder(strings.NewReader(raw))
	var check func(depth int, mustExist bool) bool
	check = func(depth int, mustExist bool) bool {
		if !review && depth > 4 {
			return false
		}
		token, err := reader.Token()
		if err != nil || token == nil && (!review || mustExist) {
			return false
		}
		opening, ok := token.(json.Delim)
		if !ok {
			return true
		}
		if opening != '{' && opening != '[' {
			return false
		}
		seen := map[string]bool{}
		for reader.More() {
			mandatory := false
			if opening == '{' {
				name, err := reader.Token()
				text, ok := name.(string)
				if err != nil || !ok || seen[strings.ToLower(text)] {
					return false
				}
				seen[strings.ToLower(text)] = true
				if depth == 0 && required[text] {
					mandatory = true
					delete(required, text)
				}
			}
			if !check(depth+1, mandatory) {
				return false
			}
		}
		end, err := reader.Token()
		return err == nil && (opening == '{' && end == json.Delim('}') || opening == '[' && end == json.Delim(']'))
	}
	if !check(0, true) || len(required) != 0 {
		return errSidecarThreadsRequest
	}
	if _, err := reader.Token(); err != io.EOF {
		return errSidecarThreadsRequest
	}
	return nil
}

// Strict JSON at the native boundary. A duplicate key must never be interpreted differently in the
// displayed choice and the request applied by the core. Only objects and arrays of bounded depth occur.
func sidecarThreadObject(raw string, value any) error {
	if err := sidecarThreadFields(raw, false); err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return errSidecarThreadsRequest
	}
	return nil
}

// Call the same person-only operation locally or over the paired network's daemon. The caller can
// supply neither a network nor a verified plan. Only a reviewed action carries a confirmation.
func (self *SidecarThreads) request(ctx context.Context, method string, p *sidecar.ThreadDaemonParams, confirmed bool) (string, error) {
	if ctx.Err() != nil || self.ctx.Err() != nil {
		return "", errSidecarThreadsUnavailable
	}
	if self.local == nil {
		if self.remote == nil {
			return "", errSidecarThreadsUnavailable
		}
		p.Network = sidecarSupportNetwork(self.remote)
		var raw json.RawMessage
		if err := self.remote.call(ctx, method, p, confirmed, &raw); err != nil {
			return "", err
		}
		return string(raw), nil
	}
	h, err := self.local()
	if err != nil {
		return "", err
	}
	if h == nil {
		return "", errSidecarThreadsUnavailable
	}
	switch method {
	case sidecar.ThreadDaemonList:
		return sidecarThreadsEncode(h.ThreadReview(ctx))
	case sidecar.ThreadDaemonWatch:
		return sidecarThreadsEncode(h.WatchThreads(ctx, p.After))
	case sidecar.ThreadDaemonPreview:
		return sidecarThreadsEncode(h.PreviewThread(ctx, p.Choice))
	case sidecar.ThreadDaemonPolicies:
		// one that was taken back on another device ends here first
		if err := h.SettleThreadFinishes(ctx); err != nil {
			return "", err
		}
		return sidecarThreadsEncode(h.ThreadFinishPolicies())
	case sidecar.ThreadDaemonAck:
		return "", h.AcknowledgeThreadDigest(p.Notice)
	case sidecar.ThreadDaemonFolders, sidecar.ThreadDaemonFolderCoverage:
		monitor, err := h.ThreadMonitor()
		if err != nil {
			return "", err
		}
		if method == sidecar.ThreadDaemonFolderCoverage {
			return sidecarThreadsEncode(monitor.FolderCoverage(ctx))
		}
		folders, err := monitor.Folders(ctx)
		if folders == nil {
			folders = []string{}
		}
		return sidecarThreadsEncode(folders, err)
	}
	if !confirmed {
		return "", errSidecarThreadsRequest
	}
	switch method {
	case sidecar.ThreadDaemonApply:
		return "", h.ApplyThread(sidecar.WithPersonStart(ctx, sidecar.SidecarActionThreadsFinish), p.Choice, p.Digest, sidecar.SidecarActConfirmed)
	case sidecar.ThreadDaemonWeekly:
		return "", h.SetThreadWeekly(p.Weekly, sidecar.SidecarActConfirmed)
	case sidecar.ThreadDaemonRevoke:
		if p.Policy == nil {
			return "", errSidecarThreadsRequest
		}
		return "", h.RevokeThreadFinish(*p.Policy, sidecar.SidecarActConfirmed)
	case sidecar.ThreadDaemonFolder:
		monitor, err := h.ThreadMonitor()
		if err != nil {
			return "", err
		}
		if p.Remove {
			return "", monitor.RemoveFolder(ctx, p.Folder)
		}
		return "", monitor.AddFolder(ctx, p.Folder)
	}
	return "", errSidecarThreadsRequest
}

// A failed read never becomes a zero count.
func sidecarThreadsEncode(value any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(value)
	return string(raw), err
}

// A missing view or incomplete count must not be displayed as an empty review. Check all groups,
// including the non-amber reviewer group, without relying on any row labels.
func sidecarThreadCursor(raw string) string {
	var review sidecar.ThreadReview
	if sidecarThreadFields(raw, true) != nil || json.Unmarshal([]byte(raw), &review) != nil || review.Groups == nil {
		return ""
	}
	hash, notice, hasNotice := strings.Cut(review.Cursor, ".")
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != hash ||
		hasNotice != (review.Digest != nil) || hasNotice && (notice == "" || review.Digest.Id != notice) {
		return ""
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	amber := false
	for _, group := range review.Groups {
		if len(group.Rows) == 0 {
			return ""
		}
		for _, row := range group.Rows {
			if row == nil || row.Id == "" || row.Revision == "" || seen[row.Id] {
				return ""
			}
			seen[row.Id] = true
			switch row.State {
			case "finished", "dropped":
				if row.Amber {
					return ""
				}
			case "open", "finishing", "gone unmerged":
				if row.Kind != "question" && row.Kind != "work" && row.Kind != "problem" || row.Amber && row.WaitsOn != "person" {
					return ""
				}
				counts[row.Kind]++
				amber = amber || row.Amber
			default:
				return ""
			}
		}
	}
	if review.Questions != counts["question"] || review.Problems != counts["problem"] || review.Work != counts["work"] || review.Amber != amber {
		return ""
	}
	return review.Cursor
}

// The full review for the active member (sidecar.ThreadReview). Distinct counts do not include
// recently closed or dropped items. A grouped problem is one thread regardless of its run count.
func (self *SidecarThreads) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		raw, err := self.request(self.ctx, sidecar.ThreadDaemonList, &sidecar.ThreadDaemonParams{}, false)
		if err != nil {
			return "", err
		}
		if sidecarThreadCursor(raw) == "" || self.ctx.Err() != nil {
			return "", errSidecarThreadsUnavailable
		}
		return raw, nil
	})
}

// Show a complete preview before prompting the user. A sheet with no digest has no approval action.
func (self *SidecarThreads) Preview(choiceJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		choice := &sidecar.ThreadChoice{}
		if err := sidecarThreadObject(choiceJson, choice); err != nil {
			return "", err
		}
		return self.request(self.ctx, sidecar.ThreadDaemonPreview, &sidecar.ThreadDaemonParams{Choice: choice}, false)
	})
}

// Apply a confirmed choice only when it still matches the reviewed operation.
func (self *SidecarThreads) apply(verb, choiceJson, digest string) error {
	choice := &sidecar.ThreadChoice{}
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != digest ||
		sidecarThreadObject(choiceJson, choice) != nil || choice.Verb != verb {
		return errSidecarThreadsRequest
	}
	_, err = self.request(self.ctx, sidecar.ThreadDaemonApply, &sidecar.ThreadDaemonParams{Choice: choice, Digest: digest}, true)
	return err
}

// The person confirmed the displayed answer or Finish plan. Publication still requires approval.
func (self *SidecarThreads) Finish(choiceJson string, digest string) error {
	return traceWithError(func() error { return self.apply(sidecar.ThreadFinish, choiceJson, digest) })
}

// The person confirmed the displayed loss and archive terms.
func (self *SidecarThreads) Drop(choiceJson string, digest string) error {
	return traceWithError(func() error { return self.apply(sidecar.ThreadDrop, choiceJson, digest) })
}

// The person confirmed restoration from the exact archive before its original deadline.
func (self *SidecarThreads) Restore(choiceJson string, digest string) error {
	return traceWithError(func() error { return self.apply(sidecar.ThreadRestore, choiceJson, digest) })
}

// The local watch waits for the next revision. The remote backend shares a serialized channel with
// other controls, so use short reads spaced as the other live views are. Never hold that channel idle.
func (self *SidecarThreads) watch(ctx context.Context, listener SidecarThreadsListener) {
	cursor := ""
	available := false
	first := true
	readCtx := ctx
	for ctx.Err() == nil {
		method := sidecar.ThreadDaemonList
		if self.local != nil && available {
			method = sidecar.ThreadDaemonWatch
		}
		text, err := self.request(readCtx, method, &sidecar.ThreadDaemonParams{After: cursor}, false)
		if ctx.Err() != nil {
			return
		}
		next := sidecarThreadCursor(text)
		if err != nil || next == "" {
			if available || first {
				listener.OnChange("")
			}
			cursor = ""
			available = false
		} else {
			if next != cursor {
				listener.OnChange(text)
			}
			cursor = next
			available = true
		}
		first = false
		if self.local != nil && available {
			continue
		}
		timer := time.NewTimer(self.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			// the next reads are this watch's own (sidecar.WithoutHolderWait)
			readCtx = sidecar.WithoutHolderWait(ctx)
		}
	}
}

// The initial state and each change, including loss of access. Sub.Close stops this listener only.
func (self *SidecarThreads) AddListener(listener SidecarThreadsListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil || self.ctx.Err() != nil {
			return newSub(func() {})
		}
		ctx, cancel := context.WithCancel(self.ctx)
		go connect.HandleError(func() {
			defer cancel()
			self.watch(ctx, listener)
		})
		return newSub(cancel)
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// The current device's registered paths. Never a directory listing or a list of other members' folders.
func (self *SidecarThreads) Folders() (string, error) {
	return traceWithReturnError(func() (string, error) {
		names, err := self.request(self.ctx, sidecar.ThreadDaemonFolders, &sidecar.ThreadDaemonParams{}, false)
		if err == nil && names == "null" {
			return "[]", nil
		}
		return names, err
	})
}

// The registered folders and status of their indexes on this device. A completed
// empty index has two zero counts. Unavailable folders carry no counts.
func (self *SidecarThreads) FolderCoverage() (string, error) {
	return traceWithReturnError(func() (string, error) {
		rows, err := self.folderCoverage(self.ctx)
		if err != nil {
			return "", err
		}
		return sidecarThreadsEncode(rows, self.ctx.Err())
	})
}

// FolderCoverage for a caller whose read ends with ctx.
func (self *SidecarThreads) folderCoverage(ctx context.Context) ([]sidecar.ThreadFolderCoverage, error) {
	raw, err := self.request(ctx, sidecar.ThreadDaemonFolderCoverage, &sidecar.ThreadDaemonParams{}, false)
	if err != nil {
		return nil, err
	}
	var result struct {
		Rows []sidecar.ThreadFolderCoverage `json:"rows"`
	}
	if sidecarThreadObject("{\"rows\":"+raw+"}", &result) != nil || result.Rows == nil {
		return nil, errSidecarThreadsRequest
	}
	seen := map[string]bool{}
	for _, row := range result.Rows {
		if row.Path == "" || seen[row.Path] || strings.ContainsRune(row.Path, 0) {
			return nil, errSidecarThreadsRequest
		}
		seen[row.Path] = true
		switch row.State {
		case "ready":
			if row.Files == nil || row.Repositories == nil || *row.Files < 0 || *row.Repositories < 0 ||
				(row.Warning != "" && row.Warning != "periodic" && row.Warning != "cache") {
				return nil, errSidecarThreadsRequest
			}
		case "indexing", "unavailable":
			if row.Files != nil || row.Repositories != nil || row.Warning != "" {
				return nil, errSidecarThreadsRequest
			}
		default:
			return nil, errSidecarThreadsRequest
		}
	}
	return result.Rows, nil
}

// Register a verified directory explicitly selected by the person.
func (self *SidecarThreads) AddFolder(path string) error {
	return traceWithError(func() error {
		if path == "" {
			return errSidecarThreadsRequest
		}
		_, err := self.request(self.ctx, sidecar.ThreadDaemonFolder, &sidecar.ThreadDaemonParams{Folder: path}, true)
		return err
	})
}

// Stop monitoring exactly the path shown in the current registration list.
func (self *SidecarThreads) RemoveFolder(path string) error {
	return traceWithError(func() error {
		if path == "" {
			return errSidecarThreadsRequest
		}
		_, err := self.request(self.ctx, sidecar.ThreadDaemonFolder, &sidecar.ThreadDaemonParams{Folder: path, Remove: true}, true)
		return err
	})
}

// Repository practices and their revocable approvals. Only Finish can create standing permission.
func (self *SidecarThreads) Policies() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.request(self.ctx, sidecar.ThreadDaemonPolicies, &sidecar.ThreadDaemonParams{}, false)
	})
}

// Revoke exactly the displayed standing permission and leave the repository's practice in place.
func (self *SidecarThreads) Revoke(policyJson string) error {
	return traceWithError(func() error {
		policy := &sidecar.ThreadFinishPolicy{}
		if sidecarThreadObject(policyJson, policy) != nil || !policy.Standing {
			return errSidecarThreadsRequest
		}
		_, err := self.request(self.ctx, sidecar.ThreadDaemonRevoke, &sidecar.ThreadDaemonParams{Policy: policy}, true)
		return err
	})
}

// An empty string disables the weekly digest. Otherwise require the person's entire local schedule.
func (self *SidecarThreads) SetWeekly(weeklyJson string) error {
	return traceWithError(func() error {
		p := &sidecar.ThreadDaemonParams{}
		if weeklyJson != "" {
			weekly := &sidecar.ThreadWeekly{}
			var fields map[string]json.RawMessage
			if sidecarThreadObject(weeklyJson, weekly) != nil || json.Unmarshal([]byte(weeklyJson), &fields) != nil ||
				fields["day"] == nil || fields["hour"] == nil || fields["minute"] == nil || weekly.Day < time.Sunday || weekly.Day > time.Saturday ||
				weekly.Hour < 0 || weekly.Hour >= 24 || weekly.Minute < 0 || weekly.Minute >= 60 {
				return errSidecarThreadsRequest
			}
			p.Weekly = weekly
		}
		_, err := self.request(self.ctx, sidecar.ThreadDaemonWeekly, p, true)
		return err
	})
}

// Clear only the current reminder, after opening its review.
func (self *SidecarThreads) Acknowledge(notice string) error {
	return traceWithError(func() error {
		if notice == "" {
			return errSidecarThreadsRequest
		}
		_, err := self.request(self.ctx, sidecar.ThreadDaemonAck, &sidecar.ThreadDaemonParams{Notice: notice}, false)
		return err
	})
}
