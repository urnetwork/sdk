//go:build !ios_extension && !js

package sdk

// crash_report_view_controller.go -- whether the app asks the user to send
// the crash reports it kept (crash_reports.go), and the answer.
//
// Owner, 2026-12-08: "Store the recent crash reports by default, and then on
// next start if there are any stored, ask the user if they want to send."
// The app shows one dialog while the snapshot's ShowPrompt is true: "The app
// closed unexpectedly. Send the crash report to help us fix it?" with Send
// and Don't send, and calls Send or DontSend with the answer.
//
// The rules, all here:
//   - The prompt shows once the controller started, when a crash report waits
//     for an answer and the api has a session to send it with. A hang alone
//     never asks: the dialog says the app closed. The hangs waiting then go
//     with the answer.
//   - Send: the reports the prompt asked about are sent, each once, then
//     forgotten. A report the upload could not send yet is sent again at the
//     next start, without asking again. Don't send: they are forgotten. Either
//     way the store remembers their digests, so MetricKit handing them over
//     again never asks about them again.
//   - Closed without an answer, the same reports are asked about at the next
//     start.
//   - After an answer, the prompt does not show again until the next start;
//     reports that come meanwhile wait for it.
//   - Nothing is sent without Send.
//
// Safe for concurrent use. Listeners are called on a goroutine of the
// controller's, one at a time, never with its state lock held; a listener
// must not wait for the controller's next snapshot. The actions return at once; the
// store's reads and writes and the upload run on goroutines of the
// controller's, so a main thread never waits on them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/urnetwork/connect/v2026"
)

// CrashReportSnapshot is one readout of the controller.
type CrashReportSnapshot struct {
	// the app shows the dialog asking to send the crash report
	ShowPrompt bool
	// the reports kept that wait for the user's answer, hangs included
	ReportCount int
	// the reports the user agreed to send that are not sent yet
	SendingCount int
}

// CrashReportListener receives every change of the snapshot.
type CrashReportListener interface {
	CrashReportChanged(snapshot *CrashReportSnapshot)
}

// crashReportSender sends one report's json; an error says why it was not.
type crashReportSender func(ctx context.Context, reportJson []byte) error

type CrashReportViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	store     *CrashReportStore
	settings  *crashReportSettings
	send      crashReportSender
	canSend   func() bool
	listeners *connect.CallbackList[CrashReportListener]

	// held by one publish at a time; taken before stateLock
	publishLock sync.Mutex
	stateLock   sync.Mutex
	started     bool
	// the user answered at this start
	answered bool
	// the reports the shown prompt asks about; empty while it does not show
	promptReportIds []string
	pendingCount    int
	approvedCount   int
	// a pass over the store is running, and another is asked for after it
	refreshing   bool
	refreshAgain bool
	// an upload pass is running, and another is asked for after it
	uploading   bool
	uploadAgain bool
	// the credential poll is running
	polling bool
	// the passes over the store and the upload passes finished, which tests
	// wait for
	refreshPasses int
	uploadPasses  int
	// the last snapshot published
	published           *CrashReportSnapshot
	removeStoreListener func()
}

// OpenCrashReportViewController opens the prompt for store's reports, sent
// on this api with the client's session. An app opens one at each launch,
// after it opened the store, and starts it once its first screen shows.
func (self *Api) OpenCrashReportViewController(store *CrashReportStore) *CrashReportViewController {
	return newCrashReportViewController(
		self.ctx,
		store,
		store.settings,
		func(ctx context.Context, reportJson []byte) error {
			return self.sendCrashReport(ctx, reportJson)
		},
		func() bool {
			return self.GetByJwt() != ""
		},
	)
}

func newCrashReportViewController(
	ctx context.Context,
	store *CrashReportStore,
	settings *crashReportSettings,
	send crashReportSender,
	canSend func() bool,
) *CrashReportViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &CrashReportViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		store:     store,
		settings:  settings,
		send:      send,
		canSend:   canSend,
		listeners: connect.NewCallbackList[CrashReportListener](),
		published: &CrashReportSnapshot{},
	}
}

// Start reads the reports kept: the prompt shows if they call for it, and the
// reports the user agreed to send before are sent. Once per controller.
func (self *CrashReportViewController) Start() {
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.started || self.ctx.Err() != nil {
			return false
		}
		self.started = true
		self.removeStoreListener = self.store.addChangeListener(func() {
			// read on a goroutine of the controller's, not the store
			// writer's (the MetricKit subscriber's queue)
			go connect.HandleError(self.refresh)
		})
		return true
	}()
	if !start {
		return
	}
	go connect.HandleError(func() {
		self.store.prune()
		self.refresh()
		self.upload()
	})
}

func (self *CrashReportViewController) Stop() {}

func (self *CrashReportViewController) Close() {
	self.cancel()
	self.stateLock.Lock()
	removeStoreListener := self.removeStoreListener
	self.removeStoreListener = nil
	self.stateLock.Unlock()
	if removeStoreListener != nil {
		removeStoreListener()
	}
}

func (self *CrashReportViewController) AddCrashReportListener(listener CrashReportListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// GetSnapshot is the current readout. Never nil.
func (self *CrashReportViewController) GetSnapshot() *CrashReportSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshotWithLock()
}

func (self *CrashReportViewController) snapshotWithLock() *CrashReportSnapshot {
	return &CrashReportSnapshot{
		ShowPrompt:   0 < len(self.promptReportIds),
		ReportCount:  self.pendingCount,
		SendingCount: self.approvedCount,
	}
}

// Send is the user's Send: the reports the prompt asked about are sent, then
// forgotten. Nothing when the prompt does not show.
func (self *CrashReportViewController) Send() {
	reportIds := self.answer()
	if len(reportIds) == 0 {
		return
	}
	go connect.HandleError(func() {
		self.store.approve(reportIds)
		self.upload()
	})
}

// DontSend is the user's Don't send: the reports the prompt asked about are
// forgotten, unsent. Nothing when the prompt does not show.
func (self *CrashReportViewController) DontSend() {
	reportIds := self.answer()
	if len(reportIds) == 0 {
		return
	}
	go connect.HandleError(func() {
		self.store.remove(reportIds)
	})
}

// Takes the answer: the prompt goes until the next start, and returns the
// reports it asked about.
func (self *CrashReportViewController) answer() []string {
	reportIds := func() []string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if len(self.promptReportIds) == 0 {
			return nil
		}
		reportIds := self.promptReportIds
		self.promptReportIds = nil
		self.answered = true
		return reportIds
	}()
	if 0 < len(reportIds) {
		// never on the caller's thread: the app's main thread
		go connect.HandleError(self.publish)
	}
	return reportIds
}

// Reads the store and decides the prompt, one pass at a time.
func (self *CrashReportViewController) refresh() {
	run := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.started || self.ctx.Err() != nil {
			return false
		}
		if self.refreshing {
			self.refreshAgain = true
			return false
		}
		self.refreshing = true
		return true
	}()
	if !run {
		return
	}
	for {
		pending, approved := self.store.entries()
		canSend := self.canSend()
		poll := false
		again := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.pendingCount = len(pending)
			self.approvedCount = len(approved)
			hasCrash := slices.ContainsFunc(pending, func(entry *crashReportEntry) bool {
				return entry.Kind == CrashReportKindCrash
			})
			switch {
			case self.answered || !hasCrash:
				self.promptReportIds = nil
			case !canSend:
				self.promptReportIds = nil
				// asks again once there is a session
				if !self.polling {
					self.polling = true
					poll = true
				}
			case len(self.promptReportIds) == 0:
				// the prompt asks about what waits as it shows
				for _, entry := range pending {
					self.promptReportIds = append(self.promptReportIds, entry.ReportId)
				}
			default:
				// a shown prompt keeps asking about its reports, less any
				// that went (the bounds)
				self.promptReportIds = slices.DeleteFunc(self.promptReportIds, func(reportId string) bool {
					return !slices.ContainsFunc(pending, func(entry *crashReportEntry) bool {
						return entry.ReportId == reportId
					})
				})
			}
			if self.refreshAgain {
				self.refreshAgain = false
				return true
			}
			self.refreshing = false
			self.refreshPasses += 1
			return false
		}()
		if poll {
			go connect.HandleError(self.pollCredential)
		}
		self.publish()
		if !again {
			return
		}
	}
}

// Looks for a session while a crash report waits for one, then reads the
// store again.
func (self *CrashReportViewController) pollCredential() {
	for !self.canSend() {
		select {
		case <-self.ctx.Done():
			return
		case <-self.settings.after(self.settings.CredentialPollInterval):
		}
	}
	self.stateLock.Lock()
	self.polling = false
	self.stateLock.Unlock()
	self.refresh()
	self.upload()
}

// Sends the reports the user agreed to send, the oldest first, one pass at a
// time. A report sent, or refused for good, is forgotten; one that could not
// be sent after UploadAttemptCount attempts waits for the next start.
func (self *CrashReportViewController) upload() {
	run := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.started || self.ctx.Err() != nil {
			return false
		}
		if self.uploading {
			self.uploadAgain = true
			return false
		}
		self.uploading = true
		return true
	}()
	if !run {
		return
	}
	defer func() {
		self.stateLock.Lock()
		self.uploading = false
		self.uploadPasses += 1
		self.stateLock.Unlock()
	}()
	for {
		_, approved := self.store.entries()
		if 0 < len(approved) && self.canSend() {
			for _, entry := range approved {
				if self.ctx.Err() != nil {
					return
				}
				self.uploadOne(entry.ReportId)
			}
		}
		again := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			again := self.uploadAgain
			self.uploadAgain = false
			return again
		}()
		if !again {
			return
		}
	}
}

func (self *CrashReportViewController) uploadOne(reportId string) {
	reportJson, err := self.store.read(reportId)
	if err != nil {
		// a report that cannot be read is never sent
		self.store.remove([]string{reportId})
		return
	}
	var sendErr error
	for attempt := 1; attempt <= self.settings.UploadAttemptCount; attempt += 1 {
		sendErr = func() error {
			ctx, cancel := context.WithTimeout(self.ctx, self.settings.UploadTimeout)
			defer cancel()
			return self.send(ctx, reportJson)
		}()
		if sendErr == nil || crashReportRefused(sendErr) {
			self.store.remove([]string{reportId})
			return
		}
		if attempt == self.settings.UploadAttemptCount {
			break
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.settings.after(self.settings.UploadRetryDelay):
		}
	}
	self.store.log.Infof("[crash-reports]a report was not sent: %s", sendErr)
}

// Whether the server refused the report for good: sending it again would be
// refused again.
func crashReportRefused(err error) bool {
	var statusErr *connect.HttpStatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	switch statusErr.StatusCode {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// Calls the listeners with the current snapshot when it changed. One publish
// at a time, so the listeners see the snapshots in the order they changed and
// never an older one after a newer one.
func (self *CrashReportViewController) publish() {
	self.publishLock.Lock()
	defer self.publishLock.Unlock()
	snapshot, changed := func() (*CrashReportSnapshot, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		snapshot := self.snapshotWithLock()
		if *snapshot == *self.published {
			return snapshot, false
		}
		self.published = snapshot
		return snapshot, true
	}()
	if !changed {
		return
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.CrashReportChanged(snapshot)
		})
	}
}

// ----- the upload -----

// The upload's arguments: one report, as the store keeps it.
type crashReportSendArgs struct {
	Reports []*crashReport `json:"reports"`
}

type crashReportSendResult struct {
	Accepted int `json:"accepted"`
}

// Sends one report with the client's session (server
// controller/crash_report_controller.go).
func (self *Api) sendCrashReport(ctx context.Context, reportJson []byte) error {
	var report crashReport
	if err := json.Unmarshal(reportJson, &report); err != nil {
		return err
	}
	byJwt := self.GetByJwt()
	if byJwt == "" {
		return errors.New("no session")
	}
	_, err := connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/client/crash-reports", self.apiUrl),
		&crashReportSendArgs{Reports: []*crashReport{&report}},
		byJwt,
		&crashReportSendResult{},
		connect.NewApiCallback[*crashReportSendResult](func(*crashReportSendResult, error) {}),
	)
	return err
}
