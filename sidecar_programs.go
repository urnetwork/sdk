//go:build !ios_extension && (!js || sidecar_page)

// The person's programs for the apps (DESIGN-COMPUTE §29.6, §29.12 and §15.3's Programs(); PROG-M13-06): the view
// controller DESIGN-UI.md's T13 (the program list) and T14 (a program's page) bind, and the shell T15 to T18's sheets
// fill, gomobile-safe, its structures JSON text, over the local core's ProgramList (the root's program_list.go) in
// process, or, on the remote backend, over ur daemon's program.* methods (the root's program_daemon.go, the ones
// ur program calls), so a desktop app shows what its daemon holds and both answer the same JSON.
//
//	List(filterJson)         {"part", "search", "status"}: §29.6's parts with T13's row fields (sidecar.ProgramListView);
//	                         part is running, scheduled, favorites, recent, all or external, "" for every part; search
//	                         narrows Recent and All; status true has each row carry its program's status object, as
//	                         Status answers it, where the agents' cards were read (none where they were not); remote:
//	                         program.list
//	Show(programId)          T14 (sidecar.ProgramPage): the graph with each agent's role, model and live state, the runs
//	                         with their spend, the schedule, the shares and the actions its trust allows; remote:
//	                         program.show
//	Run(programId, inputs)   Run again, the person's act in the app's UI (PROG-M13-05): a run from the program's
//	                         manifest, inputs a JSON object of each input's name and value (a file input's text, a
//	                         date as YYYY-MM-DD), answering sidecar.ProgramRunResult; a refusal before anything
//	                         started names its agent or input and why (sidecar.ProgramRunRefusedError); local: the
//	                         core's ProgramRun; remote: program.run, confirmed
//	Stop(programId)          the person's act in the app's UI: aborts the program's agents this device's Harness runs,
//	                         those elsewhere shown by Show as running where they run; remote: program.stop, confirmed
//	Keep(programId, version, planModels)
//	                         the person's act: saves one text of a program again as their own, whose newest one a
//	                         device wrote that was removed since; remote: program.keep, confirmed
//	Favorite(programId, on)  the person's act: a new version with the star set, following them to every device;
//	                         remote: program.favorite, confirmed
//	AddListener(listener)    OnChange with the list as it stands, then at each change of it: a part's rows, a program's
//	                         agents running and where, its spend today, its schedule, or a source turning unavailable.
//	                         Local: woken by the member's program records (ProgramStore.AddListener) and read again
//	                         every ChangeCheckInterval for the live state no feed reaches here (the agents' statuses,
//	                         this device's Harness, the spend view); remote: program.list read every
//	                         ChangeCheckInterval, since the daemon has no program watch yet
//	Status(programId)        the program's v1 status object (sidecar.ProgramStatus; DESIGN-UI.md "Program progress
//	                         and activity"): its shown run, runs running, busy, activity, last active, Needs you,
//	                         devices offline and progress, numbers and enums for the app to word; remote:
//	                         program.status
//	Subscribe(programId, l)  OnStatus with each status object as it stands, then again when it changes, at most once
//	                         per SubscribeMinInterval (twice a second), beside AddListener, which it does not
//	                         replace; programId "" follows every program, each object on its own. Local: woken by the
//	                         member's program records and every event of this device's Harness
//	                         (Sidecar.WatchProgramStatus) and read again every ChangeCheckInterval for other devices'
//	                         statuses; remote: program.status read every StatusCheckInterval. A time-only change, a
//	                         working run's last active, is no change; a failed read tells nothing
//	Items(programId, query)  {"step", "run"?, "state"?, "search"?, "cursor"?, "cells"?}: a page of one step's whole item
//	                         list, and the whole list as at most that many cells when asked, read on the device that
//	                         runs the run (sidecar.ProgramItemsPage), items_elsewhere for a run another device runs;
//	                         remote: program.items
//
// The person's acts here (Run, Stop, Keep, Favorite) are the app's to confirm in its UI, as D-CORE-13 has every wrapper's: the
// local list takes them as confirmed, and the remote backend sends them confirmed, so the daemon's /dev/tty rule for a
// caller under a harness (§29.6) does not apply to the app. A tagged sidecar refuses the star (tagged_sidecar, §29.12).
// Errors keep their codes: the core's are returned as they are, and the daemon's refusal as the daemon wrote it.
//
// Export, import, trust, share and schedule are pairs, a review answering the sheet with a review id and a call
// acting on exactly what it showed (§29.7's sheet), each declared by its own task in its own sdk file (PROG-M13-08,
// -10, -11, -15); until each lands it is listed unbuilt in §15.3's table (sidecar_surface_compute_test.go, C-29).
//
// No Harness or MCP tool reaches any of this (D-PROG-2); a listener's JSON is the list's, which carries no instruction
// text and no secret. Nothing here runs in the VPN extension. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The person's programs: the list, a program's page, Favorite and Stop. Made once per Sidecar, at Programs()'s first
// call; safe for concurrent use.
type SidecarPrograms struct {
	// the Sidecar's ctx and backends, which its methods call
	args     *sidecarComputeArgs
	settings *sidecarProgramsSettings
	// The local core's list, its change feed, its status feed and its runs, nil on the remote backend; tests set their
	// own.
	localList        func() (*sidecar.ProgramList, error)
	localWatch       func(changed func()) (func(), error)
	localStatusWatch func(changed func()) (func(), error)
	localRun         func() (*sidecar.ProgramRun, error)
	// The wait between a listener's reads, and the time a subscription's deliveries are spaced by; tests replace them.
	after func(d time.Duration) <-chan time.Time
	now   func() time.Time

	stateLock sync.Mutex
	// each open listener's end, closed with the Sidecar
	watches map[*sidecarProgramsWatch]bool
	closed  bool
}

// A listener of the person's program list.
type SidecarProgramsListener interface {
	// The list as it stands, then at each change of it: sidecar.ProgramListView's JSON.
	OnChange(changeJson string)
}

// A listener of programs' status objects.
type SidecarProgramStatusListener interface {
	// A program's status as it stands, then at each change of it: sidecar.ProgramStatus's JSON.
	OnStatus(statusJson string)
}

// The programs' tunables.
type sidecarProgramsSettings struct {
	// How often a listener reads the list again for what no change feed reaches: the agents' statuses, this device's
	// Harness, the spend view, and everything on the remote backend: 5 s.
	ChangeCheckInterval time.Duration
	// The least time between a status subscription's reads, so it delivers at most twice a second (UI-27): 500 ms.
	SubscribeMinInterval time.Duration
	// How often a status subscription on the remote backend reads the daemon again, having no feed: 1 s.
	StatusCheckInterval time.Duration
}

// The defaults, the only place one is set.
func defaultSidecarProgramsSettings() *sidecarProgramsSettings {
	return &sidecarProgramsSettings{
		ChangeCheckInterval: 5 * time.Second, SubscribeMinInterval: 500 * time.Millisecond, StatusCheckInterval: time.Second,
	}
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarPrograms(args *sidecarComputeArgs) *SidecarPrograms {
	programs := &SidecarPrograms{
		args: args, settings: defaultSidecarProgramsSettings(), after: time.After, now: time.Now,
		watches: map[*sidecarProgramsWatch]bool{},
	}
	if local := args.local; local != nil {
		programs.localList = local.ProgramList
		programs.localRun = local.ProgramRun
		programs.localWatch = func(changed func()) (func(), error) {
			store, err := local.ProgramStore()
			if err != nil {
				return nil, err
			}
			return store.AddListener(changed)
		}
		programs.localStatusWatch = local.WatchProgramStatus
	}
	return programs
}

// The daemon's program methods, as program_daemon.go names them; TestProgramsControlWireMatchesTheDaemon holds them to
// that source on the legs that build it.
const (
	sidecarControlMethodProgramList          = "program.list"
	sidecarControlMethodProgramShow          = "program.show"
	sidecarControlMethodProgramFavorite      = "program.favorite"
	sidecarControlMethodProgramPick          = "program.pick"
	sidecarControlMethodProgramSingleAttempt = "program.single_attempt"
	sidecarControlMethodProgramStop          = "program.stop"
	sidecarControlMethodProgramKeep          = "program.keep"
	sidecarControlMethodProgramRun           = "program.run"
	sidecarControlMethodProgramStatus        = "program.status"
	sidecarControlMethodProgramItems         = "program.items"
)

var (
	// What Programs answers with neither a local core nor a remote backend: a closed or bare Sidecar.
	errSidecarProgramsNoCore = errors.New("programs: this Sidecar has no core, local or remote")
	// A request the method cannot take; the text names no value it held.
	errSidecarProgramsRequest = errors.New("programs: the request is malformed")
)

// The params the daemon's methods take, as program_daemon.go names them; the daemon reads params strictly.
type sidecarControlProgramListParams struct {
	Network string `json:"network,omitempty"`
	Part    string `json:"part,omitempty"`
	Search  string `json:"search,omitempty"`
	// each row with its status object, as the desktop menu reads them (sidecar_network_menu_programs.go)
	Status bool `json:"status,omitempty"`
}

type sidecarControlProgramParams struct {
	Network string `json:"network,omitempty"`
	Program string `json:"program"`
}

type sidecarControlProgramKeepParams struct {
	Network    string            `json:"network,omitempty"`
	Program    string            `json:"program"`
	Version    string            `json:"version"`
	PlanModels map[string]string `json:"plan_models,omitempty"`
}

type sidecarControlProgramKeepReply struct {
	EntryId sidecar.Id `json:"entry_id"`
}

type sidecarControlProgramPickParams struct {
	Network      string               `json:"network,omitempty"`
	Program      string               `json:"program"`
	Pick         *sidecar.ProgramPick `json:"pick"`
	Acknowledged bool                 `json:"acknowledged,omitempty"`
}

type sidecarControlProgramFavoriteParams struct {
	Network  string `json:"network,omitempty"`
	Program  string `json:"program"`
	Favorite *bool  `json:"favorite"`
}

type sidecarControlProgramRunParams struct {
	Deadline time.Time         `json:"deadline,omitzero"`
	Network  string            `json:"network,omitempty"`
	Program  string            `json:"program"`
	Inputs   map[string]string `json:"inputs,omitempty"`
	Enclave  string            `json:"enclave,omitempty"`
}

type sidecarControlProgramStatusParams struct {
	Network string `json:"network,omitempty"`
	Program string `json:"program,omitempty"`
}

type sidecarControlProgramItemsParams struct {
	Network string `json:"network,omitempty"`
	Program string `json:"program"`
	Step    string `json:"step"`
	Run     string `json:"run,omitempty"`
	State   string `json:"state,omitempty"`
	Search  string `json:"search,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
	Cells   int    `json:"cells,omitempty"`
}

// Items's query.
type sidecarProgramsItemsQuery struct {
	Step   string `json:"step"`
	Run    string `json:"run,omitempty"`
	State  string `json:"state,omitempty"`
	Search string `json:"search,omitempty"`
	Cursor string `json:"cursor,omitempty"`
	Cells  int    `json:"cells,omitempty"`
}

// List's filter.
type sidecarProgramsFilter struct {
	Part   string `json:"part,omitempty"`
	Search string `json:"search,omitempty"`
	Status bool   `json:"status,omitempty"`
}

// The local core's list, or the remote backend to call; one of them.
func (self *SidecarPrograms) backend() (*sidecar.ProgramList, sidecarBackend, error) {
	switch {
	case self.localList != nil:
		list, err := self.localList()
		return list, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarProgramsNoCore
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarPrograms) ctx() context.Context {
	if self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// A program's id as the app gives it.
func sidecarProgramsId(programId string) (sidecar.Id, error) {
	id, err := sidecar.ParseId(programId)
	if err != nil || id == (sidecar.Id{}) {
		return sidecar.Id{}, errSidecarProgramsRequest
	}
	return id, nil
}

// A value as JSON.
func sidecarProgramsJson(value any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// The list's parts, JSON in and out (see the file header).
func (self *SidecarPrograms) List(filterJson string) (string, error) {
	return self.listWithCtx(self.ctx(), filterJson)
}

// List, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) listWithCtx(ctx context.Context, filterJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		filter := &sidecarProgramsFilter{}
		if err := sidecarComputeDecode(filterJson, filter); err != nil {
			return "", errSidecarProgramsRequest
		}
		part, err := sidecar.ParseProgramListPart(filter.Part)
		if err != nil {
			return "", err
		}
		list, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramListParams{Network: sidecarSupportNetwork(remote), Part: string(part), Search: filter.Search,
				Status: filter.Status}
			if err := remote.call(ctx, sidecarControlMethodProgramList, params, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(list.List(ctx, &sidecar.ProgramListArgs{Part: part, Search: filter.Search,
			Status: filter.Status}))
	})
}

// A program's page, JSON (sidecar.ProgramPage). Each run can include oldest with only a wait's
// kind and time. Its original approval or question is still required before acting.
func (self *SidecarPrograms) Show(programId string) (string, error) {
	return self.showWithCtx(self.ctx(), programId)
}

// Show, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) showWithCtx(ctx context.Context, programId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		list, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramParams{Network: sidecarSupportNetwork(remote), Program: id.String()}
			if err := remote.call(ctx, sidecarControlMethodProgramShow, params, false, &result); err != nil {
				return "", err
			}
			return sidecarProgramsPairedResult(result)
		}
		return sidecarProgramPageJson(ctx, list, id)
	})
}

// Starts a run of the program from its manifest with the inputs as JSON, the person's act in the app's UI: the run as
// it started, JSON (sidecar.ProgramRunResult). For a run on an approved enclave, the person
// reviews the program, inputs and exact destination before the app sends {"enclave":"name","inputs":{}}.
// An ordinary string map, even with a key named enclave or inputs, still selects this device.
func (self *SidecarPrograms) Run(programId string, inputsJson string) (string, error) {
	return self.runWithDeadline(programId, inputsJson, time.Time{})
}

// The person's override for this manual start alone, in RFC 3339.
func (self *SidecarPrograms) RunBy(programId, inputsJson, due string) (string, error) {
	deadline, err := time.Parse(time.RFC3339, due)
	if err != nil || deadline.IsZero() {
		return "", errSidecarProgramsRequest
	}
	return self.runWithDeadline(programId, inputsJson, deadline)
}

// Pass the same absolute instant to local and daemon-backed runs.
func (self *SidecarPrograms) runWithDeadline(programId, inputsJson string, deadline time.Time) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		inputs, enclave, err := sidecarProgramRunInputs(inputsJson)
		if err != nil {
			return "", err
		}
		if enclave != "" && !deadline.IsZero() {
			return "", errSidecarProgramsRequest
		}
		if self.localRun != nil {
			run, err := self.localRun()
			if err != nil {
				return "", err
			}
			return sidecarProgramsJson(run.Start(self.ctx(), &sidecar.ProgramRunArgs{Program: id, Inputs: inputs, Deadline: deadline, Enclave: enclave, Confirmed: true}))
		}
		_, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote == nil {
			return "", errSidecarProgramsNoCore
		}
		var result json.RawMessage
		params := &sidecarControlProgramRunParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Inputs: inputs, Deadline: deadline, Enclave: enclave}
		// the daemon may wait for a key's log as it reads the program and then starts the run without the app, so the call is
		// not given up meanwhile: the person would start a second run (sidecar_config_save.go)
		if err := sidecarConfigSaveApart(self.ctx(), remote, sidecarControlMethodProgramRun, params, &result); err != nil {
			return "", err
		}
		if enclave != "" {
			var started sidecar.ProgramRunResult
			// an installed template's run names its schedule, since its checks come before any agent
			if json.Unmarshal(result, &started) != nil || started.Program != id || started.Run == (sidecar.Id{}) || started.Agent == (sidecar.Id{}) && started.Schedule == nil {
				return "", errSidecarProgramsRequest
			}
		}
		return string(result), nil
	})
}

// Aborts the program's agents this device's Harness runs: the person's act in the app's UI.
func (self *SidecarPrograms) Stop(programId string) error {
	return traceWithError(func() error {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		list, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlProgramParams{Network: sidecarSupportNetwork(remote), Program: id.String()}
			return remote.call(self.ctx(), sidecarControlMethodProgramStop, params, true, &sidecar.ProgramStopResult{})
		}
		_, err = list.Stop(self.ctx(), id, true)
		return err
	})
}

// Saves one text of a program whose newest one a device wrote that was removed since, one of SidecarProgramPage.NotChecked's
// Texts by its Version, again as the person's own: their act in the app's UI. planModels is a JSON object of the model for
// each agent on a personal plan, by the agent's name, as that text's Plans showed them, "" for none.
func (self *SidecarPrograms) Keep(programId string, version string, planModels string) error {
	return traceWithError(func() error {
		models := map[string]string(nil)
		if planModels != "" && (json.Unmarshal([]byte(planModels), &models) != nil || models == nil) {
			return errSidecarProgramsRequest
		}
		return self.keepText(programId, version, models)
	})
}

// See Keep.
func (self *SidecarPrograms) keepText(programId string, version string, planModels map[string]string) error {
	id, err := sidecarProgramsId(programId)
	if err != nil {
		return err
	}
	text, err := sidecarProgramsId(version)
	if err != nil {
		return err
	}
	list, remote, err := self.backend()
	if err != nil {
		return err
	}
	if remote != nil {
		params := &sidecarControlProgramKeepParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Version: text.String(), PlanModels: planModels}
		return remote.call(self.ctx(), sidecarControlMethodProgramKeep, params, true, &sidecarControlProgramKeepReply{})
	}
	_, err = list.Keep(self.ctx(), id, text, planModels, true)
	return err
}

// Apply one explicit picker action to the entry agent on the program page's
// version. Member task defaults and already open runs are unaffected.
func (self *SidecarPrograms) SetPick(programId string, version string, task string, combination string, acknowledged bool) error {
	return traceWithError(func() error {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		entry, err := sidecarProgramsId(version)
		if err != nil {
			return err
		}
		list, remote, err := self.backend()
		if err != nil {
			return err
		}
		pair, ok := sidecar.ParsePickerCombination(combination)
		if !ok || sidecar.PickerTask(task).Label() == "" || pair.Mentor != "" && task == string(sidecar.PickerChat) {
			return errSidecarProgramsRequest
		}
		pick := &sidecar.ProgramPick{Version: entry, Task: task, Id: combination}
		if remote != nil {
			params := &sidecarControlProgramPickParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Pick: pick, Acknowledged: acknowledged}
			var reply json.RawMessage
			return remote.call(self.ctx(), sidecarControlMethodProgramPick, params, true, &reply)
		}
		return list.SetPick(self.ctx(), id, pick, acknowledged, true)
	})
}

// Stars the program, or with on false unstars it: the person's act in the app's UI. Setting the star it already has
// writes nothing.
func (self *SidecarPrograms) Favorite(programId string, on bool) error {
	return traceWithError(func() error {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		list, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlProgramFavoriteParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Favorite: &on}
			var reply json.RawMessage
			return remote.call(self.ctx(), sidecarControlMethodProgramFavorite, params, true, &reply)
		}
		_, err = list.Favorite(self.ctx(), id, on, true)
		return err
	})
}

// One listener's watch, which its Sub and the Sidecar's Close end.
type sidecarProgramsWatch struct {
	cancel context.CancelFunc
}

// Calls listener's OnChange with the list as it stands, then at each change of it, on a Go thread of its own, until the
// Sub or the Sidecar closes (see the file header). A nil listener, or a Sidecar with no core, answers an inert Sub.
func (self *SidecarPrograms) AddListener(listener SidecarProgramsListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil {
			return newSub(func() {})
		}
		_, remote, err := self.backend()
		if err != nil {
			return newSub(func() {})
		}
		ctx, cancel := context.WithCancel(self.ctx())
		watch := &sidecarProgramsWatch{cancel: cancel}
		opened := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return false
			}
			self.watches[watch] = true
			return true
		}()
		if !opened {
			cancel()
			return newSub(func() {})
		}
		wake := make(chan struct{}, 1)
		stopFeed := func() {}
		if remote == nil && self.localWatch != nil {
			// a store that cannot be watched leaves the timed reads, which answer its error as no change
			if stop, err := self.localWatch(func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}); err == nil {
				stopFeed = stop
			}
		}
		go connect.HandleError(func() {
			defer stopFeed()
			self.watch(ctx, listener, wake)
		})
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				cancel()
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.watches, watch)
			})
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Reads the list at each wake and at each ChangeCheckInterval, and tells listener when it differs from what it last
// told it. A failed read tells nothing, so an outage never reads as an empty list.
func (self *SidecarPrograms) watch(ctx context.Context, listener SidecarProgramsListener, wake <-chan struct{}) {
	told := ""
	for {
		changeJson, key, err := self.changeOf(ctx)
		if err == nil && key != told && ctx.Err() == nil {
			told = key
			listener.OnChange(changeJson)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-self.after(self.settings.ChangeCheckInterval):
		}
	}
}

// The list's JSON, and the same with its read time left out, which tells one state from another.
func (self *SidecarPrograms) changeOf(ctx context.Context) (string, string, error) {
	list, remote, err := self.backend()
	if err != nil {
		return "", "", err
	}
	view := &sidecar.ProgramListView{}
	if remote != nil {
		params := &sidecarControlProgramListParams{Network: sidecarSupportNetwork(remote)}
		if err := remote.call(ctx, sidecarControlMethodProgramList, params, false, view); err != nil {
			return "", "", err
		}
	} else if view, err = list.List(ctx, &sidecar.ProgramListArgs{}); err != nil {
		return "", "", err
	}
	changeJson, err := json.Marshal(view)
	if err != nil {
		return "", "", err
	}
	at := view.Now
	view.Now = time.Time{}
	key, err := json.Marshal(view)
	view.Now = at
	if err != nil {
		return "", "", err
	}
	return string(changeJson), string(key), nil
}

// The program's status object, JSON (sidecar.ProgramStatus). The needs_you count includes the
// member's latest verified remote waits, including while that device is offline.
func (self *SidecarPrograms) Status(programId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		list, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramStatusParams{Network: sidecarSupportNetwork(remote), Program: id.String()}
			if err := remote.call(self.ctx(), sidecarControlMethodProgramStatus, params, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(list.Status(self.ctx(), id))
	})
}

// A page of one step's items of the program's run, JSON in and out (see the file header).
func (self *SidecarPrograms) Items(programId string, queryJson string) (string, error) {
	return self.itemsWithCtx(self.ctx(), programId, queryJson)
}

// Items, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) itemsWithCtx(ctx context.Context, programId string, queryJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		query := &sidecarProgramsItemsQuery{}
		if err := sidecarComputeDecode(queryJson, query); err != nil || query.Step == "" {
			return "", errSidecarProgramsRequest
		}
		args := &sidecar.ProgramItemsArgs{Step: query.Step, State: sidecar.AgentWorkState(query.State), Search: query.Search,
			Cursor: query.Cursor, Cells: query.Cells}
		if query.Run != "" {
			run, err := sidecarProgramsId(query.Run)
			if err != nil {
				return "", err
			}
			args.Run = &run
		}
		list, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramItemsParams{Network: sidecarSupportNetwork(remote), Program: id.String(),
				Step: query.Step, Run: query.Run, State: query.State, Search: query.Search, Cursor: query.Cursor,
				Cells: query.Cells}
			if err := remote.call(ctx, sidecarControlMethodProgramItems, params, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(list.Items(ctx, id, args))
	})
}

// Calls listener's OnStatus with the program's status as it stands, then at each change of it, on a Go thread of its
// own, until the Sub or the Sidecar closes; programId "" follows every program (see the file header). A nil listener
// or a malformed id is refused, as is a Sidecar with no core; one closed answers an inert Sub.
func (self *SidecarPrograms) Subscribe(programId string, listener SidecarProgramStatusListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		if listener == nil {
			return nil, errSidecarProgramsRequest
		}
		var id *sidecar.Id
		if programId != "" {
			parsed, err := sidecarProgramsId(programId)
			if err != nil {
				return nil, err
			}
			id = &parsed
		}
		_, remote, err := self.backend()
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithCancel(self.ctx())
		watch := &sidecarProgramsWatch{cancel: cancel}
		opened := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return false
			}
			self.watches[watch] = true
			return true
		}()
		if !opened {
			cancel()
			return newSub(func() {}), nil
		}
		wake := make(chan struct{}, 1)
		stopFeed := func() {}
		if remote == nil && self.localStatusWatch != nil {
			// a feed that cannot be opened leaves the timed reads
			if stop, err := self.localStatusWatch(func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}); err == nil {
				stopFeed = stop
			}
		}
		interval := self.settings.ChangeCheckInterval
		if remote != nil {
			interval = self.settings.StatusCheckInterval
		}
		go connect.HandleError(func() {
			defer stopFeed()
			self.followStatus(ctx, id, interval, listener, wake)
		})
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				cancel()
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.watches, watch)
			})
		}), nil
	})
}

// Reads the statuses at each wake and each interval, no sooner than SubscribeMinInterval after the last read, and
// tells listener each one that differs from what it last told it of that program. A failed read tells nothing.
func (self *SidecarPrograms) followStatus(ctx context.Context, id *sidecar.Id, interval time.Duration,
	listener SidecarProgramStatusListener, wake <-chan struct{}) {
	told := map[sidecar.Id]string{}
	for {
		readAt := self.now()
		statuses, err := self.statusesOf(ctx, id)
		if err == nil {
			for _, status := range statuses {
				if status == nil {
					continue
				}
				statusJson, key, err := sidecarProgramStatusChange(status)
				if err != nil || told[status.Program] == key || ctx.Err() != nil {
					continue
				}
				told[status.Program] = key
				listener.OnStatus(statusJson)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-self.after(interval):
		}
		// a wake within SubscribeMinInterval of the last read waits out the rest, so its changes coalesce
		if rest := self.settings.SubscribeMinInterval - self.now().Sub(readAt); 0 < rest {
			select {
			case <-ctx.Done():
				return
			case <-self.after(rest):
			}
		}
	}
}

// The statuses a subscription follows: the program's, or every program's.
func (self *SidecarPrograms) statusesOf(ctx context.Context, id *sidecar.Id) ([]*sidecar.ProgramStatus, error) {
	list, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	params := &sidecarControlProgramStatusParams{}
	if id != nil {
		params.Program = id.String()
	}
	switch {
	case remote != nil && id != nil:
		params.Network = sidecarSupportNetwork(remote)
		status := &sidecar.ProgramStatus{}
		if err := remote.call(ctx, sidecarControlMethodProgramStatus, params, false, status); err != nil {
			return nil, err
		}
		return []*sidecar.ProgramStatus{status}, nil
	case remote != nil:
		params.Network = sidecarSupportNetwork(remote)
		view := &sidecar.ProgramStatusView{}
		if err := remote.call(ctx, sidecarControlMethodProgramStatus, params, false, view); err != nil {
			return nil, err
		}
		return view.Programs, nil
	case id != nil:
		status, err := list.Status(ctx, *id)
		if err != nil {
			return nil, err
		}
		return []*sidecar.ProgramStatus{status}, nil
	}
	view, err := list.Statuses(ctx)
	if err != nil {
		return nil, err
	}
	return view.Programs, nil
}

// A status's JSON, and the same without a working run's last active, which moves with every read while it works and
// so is no change.
func sidecarProgramStatusChange(status *sidecar.ProgramStatus) (string, string, error) {
	statusJson, err := json.Marshal(status)
	if err != nil {
		return "", "", err
	}
	if status.Busy != sidecar.AgentStateWorking {
		return string(statusJson), string(statusJson), nil
	}
	keyed := *status
	keyed.LastActive = nil
	key, err := json.Marshal(&keyed)
	if err != nil {
		return "", "", err
	}
	return string(statusJson), string(key), nil
}

// Ends every listener's watch at the Sidecar's Close; a listener added after it is inert.
func (self *SidecarPrograms) close() {
	watches := func() []*sidecarProgramsWatch {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		watches := []*sidecarProgramsWatch{}
		for watch := range self.watches {
			watches = append(watches, watch)
		}
		clear(self.watches)
		return watches
	}()
	for _, watch := range watches {
		watch.cancel()
	}
}
