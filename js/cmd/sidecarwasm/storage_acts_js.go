//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The storage screen's acts in the page Worker (sidecar DESIGN §18.8's Islands, §18.5's Storage(); D-SDK-36, D-SDK-33),
// a full member device's alone, beside the state app_storage answers (member_views_js.go):
//
//	app_storage_cap      this browser's cap on the island it holds, bytes or none: the person's confirmed act
//	app_storage_cache    the cache of a store another device holds: bytes, none or default
//	store_join           the store that shows a number, and with it the person's word: they compared the number with the one
//	                     that a device of that store shows, and the same joins it once that store admits this browser,
//	                     another declines it. Both are the key origin's document's alone, whose sheet names the holder
//	                     (sidecarworker's store_join.go): no holder's identity reaches the page
//	storageExport        app_storage_export's request and the page's MessagePort: the island's sealed files into the folder
//	                     the person picked, or as tar parts (storage_folder_js.go), one export at a time
//	storageImport        app_storage_import's request and the files the person picked: the export checked whole, writing
//	                     nothing, as every device checks one (sidecar's StorageImport)
//
// Each act needs this browser's admission with full rights, read again at each. store_join alone is also a waiting
// browser's, whose network keeps its store on another device: nothing admits it before the person compared that store's
// number (D-SOCK-18), the answer only chooses the store to follow, and that store's device admits it by a signature of
// its own. A browser island does not pair (D-SDK-40),
// so no act here does. A refusal is a code alone: STORAGE_ ones as sidecar's acts name them, never a name, a path or the
// browser's own words (I-13). The page sees sealed bytes and nothing else of the store.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"syscall/js"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The acts' part, and the global's calls that carry the page's port and files.
const (
	pageStorageActsPartName  = "storage_acts"
	pageFolderExportCallName = "storageExport"
	pageFolderImportCallName = "storageImport"
)

// An export or an import runs in this browser already: a code this file adds to sidecarworker's and the core's.
const pageStorageCodeRunning = "running"

// What export's into names.
const (
	pageStorageIntoFolder = "folder"
	pageStorageIntoParts  = "parts"
)

// Each act's fields beside id and op.
var (
	pageStorageActFields = map[string][]string{
		"app_storage_cap":   {"cap", "byte_count", "confirmed"},
		"app_storage_cache": {"cache", "byte_count"},
		"store_join":        {"safety_number", "decision"},
	}
	pageStorageFileActFields = map[string][]string{
		"app_storage_export": {"into"},
		"app_storage_import": {"confirmed"},
	}
)

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:  pageStorageActsPartName,
		start: startPageStorageActs,
		operations: func(op string) bool {
			_, ok := pageStorageActFields[op]
			return ok
		},
	})
	fileCall := func(name string, act func(acts *pageStorageActs, ctx context.Context, requestJson []byte, files js.Value) []byte) {
		registerPageCall(name, func(worker *pageWorker, args []js.Value) js.Value {
			requestJson, _ := stringArgument(args)
			files := js.Undefined()
			if 1 < len(args) {
				files = args[1]
			}
			return newBrowserPromise(func() (js.Value, error) {
				acts := worker.storageActs()
				if acts == nil {
					return js.ValueOf(string(pageStorageReply(requestIdOf(requestJson), sidecarworker.CodeUnavailable, nil))), nil
				}
				return js.ValueOf(string(act(acts, worker.ctx, []byte(requestJson), files))), nil
			})
		})
	}
	fileCall(pageFolderExportCallName, (*pageStorageActs).export)
	fileCall(pageFolderImportCallName, (*pageStorageActs).importCheck)
}

// What the acts ask of the network's Sidecar.
type pageStorageCore interface {
	StorageStatus() *sidecar.SidecarStorageState
	SetStorageCap(choice string, byteCount int64, origin sidecar.SidecarActOrigin) error
	SetStorageCache(choice string, byteCount int64) error
	StoreJoinStatus() *sidecar.StorageJoinStatus
	ConfirmStoreJoin(holderId sidecar.Id, number string, origin sidecar.SidecarActOrigin) error
	DeclineStoreJoin(holderId sidecar.Id, origin sidecar.SidecarActOrigin) error
	StorageExport(ctx context.Context, folder sidecar.StorageFolder, progress func(sidecar.StorageExportProgress)) (*sidecar.StorageExportResult, error)
	StorageImport(ctx context.Context, folder sidecar.StorageFolder, origin sidecar.SidecarActOrigin) (*sidecar.StorageImportOffer, error)
}

var _ pageStorageCore = (*sidecar.Sidecar)(nil)

// One network's storage acts. Safe for concurrent use.
type pageStorageActs struct {
	core     pageStorageCore
	settings *pageStorageFolderSettings
	// the member whose device this browser is, admitted with full rights
	member func(write bool) (sidecar.Id, error)
	// whether this browser waits for a store another device holds, which it may choose before any device admitted it
	waiting func() bool
	// the directory tar parts are staged in, the network's one for an export's parts, opened for one export at a time
	staging func() (*opfsRoot, error)
	// held by whichever export has that directory, storage_export_js.go's too
	roomLock *sync.Mutex
	cancel   context.CancelFunc
	ctx      context.Context

	// held through an export or an import, so one at a time reads the store
	fileLock sync.Mutex
}

// The acts over network's Sidecar, once what a killed export staged is cleared.
func startPageStorageActs(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.ctx == nil || network.local == nil || network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	disk := newOpfsFs(sidecar.SidecarInstanceForMember(network.networkId, network.memberId), defaultOpfsSettings())
	settings := defaultPageStorageFolderSettings()
	ctx, cancel := context.WithCancel(network.ctx)
	self := &pageStorageActs{
		core: network.local, settings: settings, member: network.viewMember, waiting: network.awaitsStore,
		staging: func() (*opfsRoot, error) {
			root, err := disk.OpenStorageRoot(network.networkId.String() + pageStorageExportSuffix)
			if err != nil {
				return nil, err
			}
			staging := root.(*opfsRoot)
			if err := clearPageStaging(staging, settings.ListPageCount); err != nil {
				staging.Close()
				return nil, err
			}
			return staging, nil
		},
		roomLock: &network.exportRoomLock, ctx: ctx, cancel: cancel,
	}
	go connect.HandleError(func() {
		self.fileLock.Lock()
		defer self.fileLock.Unlock()
		if self.ctx.Err() != nil {
			// closed first: the staging directory may be the next page's by now
			return
		}
		if !self.roomLock.TryLock() {
			// an export has it, and cleared it as it began
			return
		}
		defer self.roomLock.Unlock()
		// a browser without these files has staged none
		if staging, err := self.staging(); err == nil {
			staging.Close()
		}
	})
	return self, nil
}

// Ends an export under way and waits until it let go of the store.
func (self *pageStorageActs) Close() {
	self.cancel()
	self.fileLock.Lock()
	defer self.fileLock.Unlock()
}

// The network's storage acts, nil where it has none.
func (self *pageWorker) storageActs() *pageStorageActs {
	network := self.current()
	if network == nil {
		return nil
	}
	for _, entry := range network.components {
		if acts, ok := entry.component.(*pageStorageActs); ok {
			return acts
		}
	}
	return nil
}

// The id a request may be answered under, "" for none.
func requestIdOf(requestJson string) string {
	request := &struct {
		Id string `json:"id"`
	}{}
	if json.Unmarshal([]byte(requestJson), request) != nil || !pageRequestIdReadable(request.Id) {
		return ""
	}
	return request.Id
}

// The reply to id: view, or the refusal code where it is not "".
func pageStorageReply(id string, code string, view any) []byte {
	encoded, err := json.Marshal(&pageViewReply{Id: id, Ok: code == "", Code: code, View: view})
	if err != nil {
		encoded, _ = json.Marshal(&pageViewReply{Id: id, Code: sidecarworker.CodeFailed})
	}
	return encoded
}

// What the page is told of err.
func pageStorageCode(err error) string {
	// a store too slow for a request's own time ends it with a cancel that nobody asked for
	unanswered := errors.Is(err, sidecar.ErrEvsReplyCut) || errors.Is(err, sidecar.ErrEvsReplyLate)
	switch {
	case sidecar.EvsForkFound(err):
		// whatever ended the act beside it
		return sidecarworker.CodeUnverified
	case errors.Is(err, errPageFolderEnded):
		return sidecarworker.CodeCancelled
	case errors.Is(err, errPageExportRunning):
		return pageStorageCodeRunning
	case !unanswered && errors.Is(err, context.Canceled):
		return sidecarworker.CodeCancelled
	case errors.Is(err, errPagePickedFiles):
		return sidecar.StorageRefusalExportInvalid
	case errors.Is(err, errPageFolderRefused), errors.Is(err, sidecar.ErrStorageDiskFull):
		return sidecar.StorageRefusalFolder
	case errors.Is(err, sidecar.ErrStorageChoice), errors.Is(err, sidecar.ErrStorageJoinUnknown):
		return sidecarworker.CodeInvalid
	case errors.Is(err, sidecar.ErrStorageJoinMismatch):
		return sidecar.StorageRefusalPairMismatch
	}
	if refusal := sidecar.StorageActRefusal(err); refusal != nil {
		return refusal.Code
	}
	if unanswered {
		return sidecarworker.CodeUnavailable
	}
	return sidecarworker.CodeFailed
}

// The request's fields, once they check and this browser is admitted to act; the refusal's code otherwise.
func (self *pageStorageActs) request(raw []byte, operations map[string][]string) (map[string]string, string) {
	args, ok := parsePageFields(raw, operations)
	if !ok {
		return args, sidecarworker.CodeInvalid
	}
	if member, err := self.member(true); (err != nil || member == (sidecar.Id{})) && (args["op"] != sidecarworker.OperationStoreJoin || !self.waiting()) {
		return args, sidecarworker.CodeUnavailable
	}
	return args, ""
}

// One of the acts that carry no files.
func (self *pageStorageActs) HandleJson(ctx context.Context, raw []byte) []byte {
	args, code := self.request(raw, pageStorageActFields)
	if code != "" {
		return pageStorageReply(args["id"], code, nil)
	}
	if args["op"] == sidecarworker.OperationStoreJoin {
		store, err := joinPageStore(self.core, args["safety_number"], args["decision"], sidecarworker.StoreJoinOpensNetwork)
		if err != nil {
			return pageStorageReply(args["id"], pageStorageCode(err), nil)
		}
		return pageStorageReply(args["id"], "", store)
	}
	if err := self.act(args); err != nil {
		code = pageStorageCode(err)
	}
	return pageStorageReply(args["id"], code, nil)
}

// See HandleJson.
func (self *pageStorageActs) act(args map[string]string) error {
	byteCount := int64(0)
	if text, ok := args["byte_count"]; ok {
		var err error
		if byteCount, err = strconv.ParseInt(text, 10, 64); err != nil {
			return sidecar.ErrStorageChoice
		}
	}
	switch args["op"] {
	case "app_storage_cache":
		return self.core.SetStorageCache(args["cache"], byteCount)
	case "app_storage_cap":
		if args["confirmed"] != "yes" {
			return sidecar.ErrStorageChoice
		}
		return self.core.SetStorageCap(args["cap"], byteCount, sidecar.SidecarActConfirmed)
	}
	return sidecar.ErrStorageChoice
}

// The part of the core that joins a store.
type pageStoreJoiner interface {
	StoreJoinStatus() *sidecar.StorageJoinStatus
	ConfirmStoreJoin(holderId sidecar.Id, number string, origin sidecar.SidecarActOrigin) error
	DeclineStoreJoin(holderId sidecar.Id, origin sidecar.SidecarActOrigin) error
}

// The store that shows number, among those core found, verified and still offers, once it took the person's word on it: ""
// only reads it. opens is what a yes opens to this browser.
func joinPageStore(core pageStoreJoiner, number string, decision string, opens string) (*sidecarworker.StoreJoinView, error) {
	for _, candidate := range core.StoreJoinStatus().Candidates {
		if number == "" || !candidate.Verified || candidate.Declined || candidate.SafetyNumber != number {
			continue
		}
		err := error(nil)
		switch decision {
		case "":
		case sidecarworker.StoreJoinSame:
			err = core.ConfirmStoreJoin(candidate.HolderId, number, sidecar.SidecarActConfirmed)
		case sidecarworker.StoreJoinDifferent:
			err = core.DeclineStoreJoin(candidate.HolderId, sidecar.SidecarActConfirmed)
		default:
			err = sidecar.ErrStorageJoinUnknown
		}
		if err != nil {
			return nil, err
		}
		return sidecarworker.NewStoreJoinView(candidate, opens), nil
	}
	return nil, sidecar.ErrStorageJoinUnknown
}

// An export as the page shows it, once whole or as it goes.
type pageFolderExportView struct {
	Objects int64 `json:"objects"`
	// What it holds, what this run wrote, and what the folder already held of it.
	Bytes   int64 `json:"bytes,omitempty"`
	Written int64 `json:"written"`
	Kept    int64 `json:"kept,omitempty"`
}

// storageExport: the island's sealed files through port, the reply once every file is in the person's folder, or once
// they saved the last part.
func (self *pageStorageActs) export(ctx context.Context, raw []byte, files js.Value) []byte {
	args, code := self.request(raw, pageStorageFileActFields)
	into := args["into"]
	if code == "" && (args["op"] != "app_storage_export" || into != pageStorageIntoFolder && into != pageStorageIntoParts) {
		code = sidecarworker.CodeInvalid
	}
	if code == "" {
		// a hosted store is URnetwork's, and another device's is that device's to export
		if status := self.core.StorageStatus(); status == nil || status.Mode == string(sidecar.StorageModeHosted) {
			code = sidecar.StorageRefusalRefused
		} else if !status.HolderThis {
			code = sidecar.StorageRefusalNotDriver
		}
	}
	if code != "" {
		return pageStorageReply(args["id"], code, nil)
	}
	if !self.fileLock.TryLock() {
		return pageStorageReply(args["id"], pageStorageCodeRunning, nil)
	}
	defer self.fileLock.Unlock()
	if self.ctx.Err() != nil {
		// the acts closed after this call found them: the staging directory may be the next page's by now
		return pageStorageReply(args["id"], sidecarworker.CodeCancelled, nil)
	}
	view, err := self.exportTo(ctx, into, files)
	if err != nil {
		return pageStorageReply(args["id"], pageStorageCode(err), nil)
	}
	return pageStorageReply(args["id"], "", view)
}

// See export. The caller holds fileLock.
func (self *pageStorageActs) exportTo(ctx context.Context, into string, value js.Value) (*pageFolderExportView, error) {
	port, err := newPageFolderPort(value)
	if err != nil {
		return nil, err
	}
	defer port.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go connect.HandleError(func() {
		// the page's cancel, or this browser's end of the network
		select {
		case <-port.ended:
		case <-self.ctx.Done():
		case <-ctx.Done():
		}
		cancel()
	})
	var folder sidecar.StorageFolder = &pagePortFolder{ctx: ctx, port: port, settings: self.settings}
	finish := func() error { return nil }
	if into == pageStorageIntoParts {
		if !self.roomLock.TryLock() {
			return nil, errPageExportRunning
		}
		defer self.roomLock.Unlock()
		staging, err := self.staging()
		if err != nil {
			return nil, err
		}
		parts := newPageTarParts(ctx, port, staging, self.settings)
		defer parts.Close()
		folder, finish = parts, parts.finish
	}
	result, err := self.core.StorageExport(ctx, folder, func(progress sidecar.StorageExportProgress) {
		port.tell(map[string]any{"op": "progress", "objects": progress.ObjectCount, "bytes": progress.ByteCount, "written": progress.WrittenByteCount})
	})
	if err == nil {
		err = finish()
	}
	if err != nil {
		if port.hasEnded() {
			err = errPageFolderEnded
		}
		return nil, err
	}
	view := &pageFolderExportView{Written: result.WrittenByteCount, Kept: result.KeptByteCount}
	if result.Manifest != nil {
		view.Objects = int64(min(result.Manifest.GetObjectCount(), uint64(1)<<62))
	}
	return view, nil
}

// storageImport: the files checked whole against this network's log, writing nothing.
func (self *pageStorageActs) importCheck(ctx context.Context, raw []byte, files js.Value) []byte {
	args, code := self.request(raw, pageStorageFileActFields)
	if code == "" && (args["op"] != "app_storage_import" || args["confirmed"] != "yes") {
		code = sidecarworker.CodeInvalid
	}
	if code != "" {
		return pageStorageReply(args["id"], code, nil)
	}
	if !self.fileLock.TryLock() {
		return pageStorageReply(args["id"], pageStorageCodeRunning, nil)
	}
	defer self.fileLock.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(self.ctx, cancel)()
	view, err := self.importFrom(ctx, files)
	if err != nil {
		return pageStorageReply(args["id"], pageStorageCode(err), nil)
	}
	return pageStorageReply(args["id"], "", view)
}

// A checked export as the page shows it.
type pageFolderImportView struct {
	Objects uint64 `json:"objects"`
	Repos   int    `json:"repos"`
	// When the export was made, in milliseconds.
	Time int64 `json:"time"`
}

// See importCheck. The caller holds fileLock.
func (self *pageStorageActs) importFrom(ctx context.Context, files js.Value) (*pageFolderImportView, error) {
	picked, err := newPagePickedFiles(ctx, files, self.settings)
	if err != nil {
		return nil, err
	}
	offer, err := self.core.StorageImport(ctx, picked, sidecar.SidecarActConfirmed)
	if err != nil {
		return nil, err
	}
	defer offer.Reader.Close()
	manifest := offer.Reader.Manifest()
	return &pageFolderImportView{Objects: manifest.GetObjectCount(), Repos: len(manifest.GetRepos()), Time: manifest.GetTimeMs()}, nil
}

// How this browser joins its network's store, as the page shows it: the stage, and each store that waits for the
// person's comparison by its number alone.
type pageJoinView struct {
	Stage string `json:"stage"`
	// The person's number for each store found and verified, those declined left out.
	Numbers []*sidecarworker.AdmissionStore `json:"numbers,omitempty"`
}

// status without a holder's identity or the join's own words.
func pageJoinViewOf(status *sidecar.StorageJoinStatus) *pageJoinView {
	if status == nil {
		return nil
	}
	view := &pageJoinView{Stage: string(status.Stage)}
	if status.Stage == sidecar.StorageJoinJoined {
		return view
	}
	for _, candidate := range status.Candidates {
		if candidate.Verified && !candidate.Declined && candidate.SafetyNumber != "" {
			view.Numbers = append(view.Numbers, &sidecarworker.AdmissionStore{Number: candidate.SafetyNumber, Confirmed: candidate.Confirmed})
		}
	}
	return view
}

// Whether the browser promised to keep this origin's storage under pressure.
func pageStoragePersisted() bool {
	persisted, err := awaitBrowser(js.Global().Get("navigator").Get("storage"), "persisted")
	return err == nil && persisted.Type() == js.TypeBoolean && persisted.Bool()
}
