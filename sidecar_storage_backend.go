//go:build !ios_extension && !js

// Storage()'s two backends (sidecar_storage.go's sidecarStorageBackend) for the status, the caps, the store indexer,
// the export and the import; the migrations' and the pairings' calls are in their own files.
//
//	local   the core in this process: StorageStatus and storage_acts.go's acts, each the person's confirmed act;
//	        StorageExport and StorageImport over a directory the core opens. A refusal is the core's own
//	        (StorageActRefusal), its code and words unchanged
//	remote  ur daemon's storage methods (§5.8), named here since a mobile build links none of the daemon's code, and
//	        held to the root's by sidecar_storage_remote_test.go. storage.status, storage.cache, storage.keep,
//	        storage.export and storage.migrations go plain; storage.cap, storage.designate, storage.import, storage.migrate,
//	        storage.pause, storage.resume, storage.pair and storage.unpair go confirmed. A reply's refusal,
//	        {refusal: {code, message}}, is the answer; a daemon's rpc error is the call's
//
// A remote export is the daemon's job: the first call starts it and each repeat call answers its progress, the first
// after its end how it ended, so the backend asks every ExportPollInterval until it ends. A phone's backup switch has
// no daemon method, since no daemon is a phone: the remote backend refuses it at once.

package sdk

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's storage methods (daemon_storage*.go), as their owners name them.
const (
	sidecarControlMethodStorageStatus       = "storage.status"
	sidecarControlMethodStorageCache        = "storage.cache"
	sidecarControlMethodStorageKeep         = "storage.keep"
	sidecarControlMethodStorageCap          = "storage.cap"
	sidecarControlMethodStorageFormat2      = "storage.format2"
	sidecarControlMethodStorageDesignate    = "storage.designate"
	sidecarControlMethodStorageExport       = "storage.export"
	sidecarControlMethodStorageImport       = "storage.import"
	sidecarControlMethodStorageLeftExport   = "storage.left.export"
	sidecarControlMethodStorageMigrations   = "storage.migrations"
	sidecarControlMethodStorageMigrate      = "storage.migrate"
	sidecarControlMethodStoragePause        = "storage.pause"
	sidecarControlMethodStorageResume       = "storage.resume"
	sidecarControlMethodStoragePairings     = "storage.pairings"
	sidecarControlMethodStoragePair         = "storage.pair"
	sidecarControlMethodStoragePairBegin    = "storage.pair.begin"
	sidecarControlMethodStoragePairFinish   = "storage.pair.finish"
	sidecarControlMethodStorageUnpair       = "storage.unpair"
	sidecarControlMethodStorageUnpairBegin  = "storage.unpair.begin"
	sidecarControlMethodStorageUnpairFinish = "storage.unpair.finish"
)

// A refusal as a reply carries it.
type sidecarControlStorageRefusal struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// The refusal as an act's answer, nil for none.
func (self *sidecarControlStorageRefusal) refusal() error {
	if self == nil {
		return nil
	}
	return &sidecarStorageRefusal{code: self.Code, message: self.Message}
}

// storage.status's params, and every storage method's network alone.
type sidecarControlStorageParams struct {
	Network string `json:"network,omitempty"`
}

// storage.cache's params.
type sidecarControlStorageCacheParams struct {
	Network   string `json:"network,omitempty"`
	Cache     string `json:"cache"`
	ByteCount int64  `json:"byte_count,omitempty"`
}

// storage.keep's params, and what its keep says.
type sidecarControlStorageKeepParams struct {
	Network string `json:"network,omitempty"`
	RepoId  string `json:"repo_id"`
	Keep    string `json:"keep,omitempty"`
}

const (
	sidecarControlStorageKeepOn  = "on"
	sidecarControlStorageKeepOff = "off"
)

// storage.cap's params.
type sidecarControlStorageCapParams struct {
	Network   string `json:"network,omitempty"`
	Cap       string `json:"cap"`
	ByteCount int64  `json:"byte_count,omitempty"`
}

// Whether a held store takes storage format 2, and which of its deletions run.
type sidecarStorageFormat2 struct {
	on    bool
	purge bool
	drop  bool
}

// storage.format2's params, and what its format2 says.
type sidecarControlStorageFormat2Params struct {
	Network string `json:"network,omitempty"`
	Format2 string `json:"format2"`
	Purge   bool   `json:"purge,omitempty"`
	Drop    bool   `json:"drop,omitempty"`
}

const (
	sidecarControlStorageFormat2On  = "on"
	sidecarControlStorageFormat2Off = "off"
)

// storage.designate's params.
type sidecarControlStorageDesignateParams struct {
	Network string `json:"network,omitempty"`
	Subject string `json:"subject,omitempty"`
	Enclave string `json:"enclave,omitempty"`
	Remove  bool   `json:"remove,omitempty"`
}

// storage.export's and storage.import's params.
type sidecarControlStorageFolderParams struct {
	Network string `json:"network,omitempty"`
	Dir     string `json:"dir"`
}

// An import's params: the folder, or the giving up of what an earlier one brought back.
type sidecarControlStorageImportParams struct {
	Network string `json:"network,omitempty"`
	Dir     string `json:"dir,omitempty"`
	GiveUp  bool   `json:"give_up,omitempty"`
}

// The status methods' reply: the state after the call, or a refusal.
type sidecarControlStorageReply struct {
	Storage *sidecarControlEventStorage   `json:"storage,omitempty"`
	Refusal *sidecarControlStorageRefusal `json:"refusal,omitempty"`
	// storage.status alone: this device is an Owner's (QD-1877), which the bar reads (sidecar_storage_bar.go).
	OwnerDevice bool `json:"owner_device,omitempty"`
	// storage.keep alone: the device keeps the repo offline.
	KeptOffline bool `json:"kept_offline,omitempty"`
}

// The status, or the refusal, or errSidecarStorageReply for neither.
func (self *sidecarControlStorageReply) answer() (*SidecarStorageStatus, error) {
	if err := self.Refusal.refusal(); err != nil {
		return nil, err
	}
	if self.Storage == nil {
		return nil, errSidecarStorageReply
	}
	return self.Storage.boundStatus(), nil
}

// An export job as storage.export answers it.
type sidecarControlStorageExportJob struct {
	State            string                        `json:"state"`
	ObjectCount      int64                         `json:"object_count"`
	ByteCount        int64                         `json:"byte_count"`
	WrittenByteCount int64                         `json:"written_byte_count"`
	KeptByteCount    int64                         `json:"kept_byte_count,omitempty"`
	Refusal          *sidecarControlStorageRefusal `json:"refusal,omitempty"`
	Error            string                        `json:"error,omitempty"`
}

// storage.export's reply.
type sidecarControlStorageExportReply struct {
	Export  *sidecarControlStorageExportJob `json:"export,omitempty"`
	Refusal *sidecarControlStorageRefusal   `json:"refusal,omitempty"`
}

// storage.import's reply: the check, and the refusal of what is not built, or a refusal of the check.
type sidecarControlStorageImportReply struct {
	Import   *struct{}                     `json:"import,omitempty"`
	Restored string                        `json:"restored,omitempty"`
	Refusal  *sidecarControlStorageRefusal `json:"refusal,omitempty"`
}

// storage.left.export's reply: the folder it made and how many items could not be read, or a refusal.
type sidecarControlStorageLeftReply struct {
	Dir       string                        `json:"dir,omitempty"`
	Unwritten int                           `json:"unwritten,omitempty"`
	Refusal   *sidecarControlStorageRefusal `json:"refusal,omitempty"`
}

// The core in this process.
type sidecarStorageLocalBackend struct {
	local *sidecar.Sidecar
	// Admits an act that writes the state directory or reads the store, which the Sidecar's Close joins.
	beginWork func() (func(), bool)
	// The migrations' acts, each a job that ends with the Sidecar.
	jobs *sidecar.StorageMigrationJobs
}

// The core's refusal of err as the sdk's, the error unchanged where it is no refusal.
func sidecarStorageLocalErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sidecar.ErrStorageChoice) || errors.Is(err, sidecar.ErrStorageMigrateParams) {
		return &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: err.Error()}
	}
	if refusal := sidecar.StorageActRefusal(err); refusal != nil {
		return &sidecarStorageRefusal{code: refusal.Code, message: refusal.Message}
	}
	return err
}

// Runs act as local work, or answers errSidecarStorageClosed once the Sidecar closed.
func (self *sidecarStorageLocalBackend) work(act func() error) error {
	if self.beginWork != nil {
		end, ok := self.beginWork()
		if !ok {
			return errSidecarStorageClosed
		}
		defer end()
	}
	return act()
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) status(ctx context.Context) (*SidecarStorageStatus, error) {
	return sidecarStorageStatusOf(self.local.StorageStatus()), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) setCap(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error) {
	err := self.work(func() error {
		return self.local.SetStorageCap(choice, byteCount, sidecar.SidecarActConfirmed)
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.status(ctx)
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) setFormat2(ctx context.Context, format2 sidecarStorageFormat2) (*SidecarStorageStatus, error) {
	err := self.work(func() error {
		return self.local.SetStorageFormat2(ctx, sidecar.StorageFormat2{On: format2.on, Purge: format2.purge, Drop: format2.drop}, sidecar.SidecarActConfirmed)
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.status(ctx)
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) setCache(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error) {
	err := self.work(func() error {
		return self.local.SetStorageCache(choice, byteCount)
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.status(ctx)
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) keepOffline(ctx context.Context, repoId *Id, keep *bool) (bool, error) {
	kept := false
	err := self.work(func() error {
		if keep != nil {
			if err := self.local.SetStorageKeepOffline(sidecar.Id(repoId.id), *keep); err != nil {
				return err
			}
		}
		var err error
		kept, err = self.local.StorageKeepsOffline(sidecar.Id(repoId.id))
		return err
	})
	if err != nil {
		return false, sidecarStorageLocalErr(err)
	}
	return kept, nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) setBackup(ctx context.Context, enabled bool) (*SidecarStorageStatus, error) {
	err := self.work(func() error {
		return self.local.SetStorageBackup(enabled, sidecar.SidecarActConfirmed)
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.status(ctx)
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) setStoreIndexer(ctx context.Context, sidecarId *Id, enclaveId *Id, signer SidecarPresenceSigner) (*SidecarStorageStatus, error) {
	err := self.work(func() error {
		if sidecarId == nil && enclaveId == nil {
			_, err := self.local.ProposeStoreRemoval(ctx, sidecar.SidecarActConfirmed)
			return err
		}
		return self.local.DesignateStoreHolder(ctx, sidecarCoreIdOf(sidecarId), sidecarCoreIdOf(enclaveId), sidecar.SidecarActConfirmed,
			sidecarPresenceCheckOf(signer))
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.status(ctx)
}

// A directory the core opens: an absolute path alone, as the daemon takes it.
func sidecarStorageLocalFolder(dir string) (sidecar.StorageFolder, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, &sidecarStorageRefusal{code: sidecarStorageFolder, message: "the folder is no absolute directory"}
	}
	folder, err := sidecar.NewStorageDirFolder(filepath.Clean(dir))
	if err != nil {
		return nil, &sidecarStorageRefusal{code: sidecarStorageFolder, message: err.Error()}
	}
	return folder, nil
}

// The folder dir names: through the app's seam where set (sidecar_storage_folders.go), else a path the core opens.
func sidecarStorageLocalFolderOf(dir string, folders SidecarStorageFolders) (sidecar.StorageFolder, error) {
	if folders != nil {
		return newSidecarStorageSeamFolder(folders, dir), nil
	}
	return sidecarStorageLocalFolder(dir)
}

// Why this device exports no store in mode, holder where it holds it itself, nil where it may ask: an island's store is
// exported by its own device alone, a network's also through the device that holds it (§11.13.1).
func sidecarStorageExportRefusal(mode string, holder bool) *sidecarStorageRefusal {
	switch {
	case mode == sidecarStorageModeHosted:
		return &sidecarStorageRefusal{code: sidecarStorageRefused, message: "a hosted network's store is URnetwork's: exporting it is not built"}
	case !holder && mode == sidecarStorageModeIsland:
		return &sidecarStorageRefusal{code: sidecarStorageNotDriver, message: "only the device that holds an island's store exports it"}
	}
	return nil
}

// See sidecarStorageBackend. The store this device holds, or the network's that another device holds, which its holder
// hands to an Owner's consented device alone; refused before the folder is touched for any other.
func (self *sidecarStorageLocalBackend) export(ctx context.Context, dir string, folders SidecarStorageFolders, progress func(*sidecarStorageExport)) (*sidecarStorageExport, error) {
	state := self.local.StorageStatus()
	if refusal := sidecarStorageExportRefusal(state.Mode, state.HolderThis); refusal != nil {
		return nil, refusal
	}
	folder, err := sidecarStorageLocalFolderOf(dir, folders)
	if err != nil {
		return nil, err
	}
	var ended *sidecarStorageExport
	err = self.work(func() error {
		result, err := self.local.StorageExport(ctx, folder, func(step sidecar.StorageExportProgress) {
			progress(&sidecarStorageExport{
				State: sidecarStorageExportRunning, ObjectCount: step.ObjectCount, ByteCount: step.ByteCount,
				WrittenByteCount: step.WrittenByteCount,
			})
		})
		if err != nil {
			return err
		}
		ended = &sidecarStorageExport{
			State: sidecarStorageExportDone, WrittenByteCount: result.WrittenByteCount, KeptByteCount: result.KeptByteCount,
		}
		if manifest := result.Manifest; manifest != nil {
			ended.ObjectCount = int64(min(manifest.GetObjectCount(), uint64(1)<<62))
		}
		return nil
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return ended, nil
}

// See sidecarStorageBackend: the whole check, then the restore or the refusal of what is not built, as the daemon
// answers.
func (self *sidecarStorageLocalBackend) importExport(ctx context.Context, dir string, folders SidecarStorageFolders) (string, error) {
	folder, err := sidecarStorageLocalFolderOf(dir, folders)
	if err != nil {
		return "", err
	}
	restored := ""
	err = self.work(func() error {
		offer, err := self.local.StorageImport(ctx, folder, sidecar.SidecarActConfirmed)
		if err != nil {
			return sidecarStorageLocalErr(err)
		}
		defer offer.Reader.Close()
		if !offer.AnotherLog {
			return &sidecarStorageRefusal{code: sidecarStorageRefused, message: sidecarStorageRefusedImportNotBuilt}
		}
		if err := self.local.StorageRestoreExport(ctx, offer, sidecar.SidecarActConfirmed); err != nil {
			return sidecarStorageLocalErr(err)
		}
		restored = self.local.StorageStatus().Restored
		return nil
	})
	return restored, err
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) giveUpImport(ctx context.Context) error {
	return self.work(func() error {
		return sidecarStorageLocalErr(self.local.StorageRestoreGiveUp(ctx, sidecar.SidecarActConfirmed))
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) exportLeft(ctx context.Context, dir string) (sidecarStorageLeft, error) {
	left := sidecarStorageLeft{}
	err := self.work(func() error {
		exported, err := self.local.ExportStorageLeft(ctx, dir, sidecar.SidecarActConfirmed)
		if err != nil {
			return sidecarStorageLocalErr(err)
		}
		left = sidecarStorageLeftOf(exported)
		return nil
	})
	return left, err
}

// What the app hears of the core's export.
func sidecarStorageLeftOf(exported *sidecar.StorageLeftExport) sidecarStorageLeft {
	return sidecarStorageLeft{dir: exported.Dir, unwritten: exported.UnwrittenCount}
}

// The core's id of id, nil for nil.
func sidecarCoreIdOf(id *Id) *sidecar.Id {
	if id == nil {
		return nil
	}
	coreId := sidecar.Id(id.id)
	return &coreId
}

// The store's modes, as the status names them.
const (
	sidecarStorageModeHosted = "hosted"
	sidecarStorageModeIsland = "island"
)

// ur daemon, over the remote backend's control session.
type sidecarStorageRemoteBackend struct {
	remote sidecarBackend
	// How long a remote export waits between asks, on the clock after waits on.
	exportPollInterval time.Duration
	after              func(time.Duration) <-chan time.Time
}

// The network the pairing bound, as a storage method's network argument: "" before a pairing.
func (self *sidecarStorageRemoteBackend) network() string {
	if named, ok := self.remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}

// A status method's call.
func (self *sidecarStorageRemoteBackend) callStatus(ctx context.Context, method string, params any, confirmed bool) (*SidecarStorageStatus, error) {
	reply := &sidecarControlStorageReply{}
	if err := self.remote.call(ctx, method, params, confirmed, reply); err != nil {
		return nil, err
	}
	return reply.answer()
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) status(ctx context.Context) (*SidecarStorageStatus, error) {
	return self.callStatus(ctx, sidecarControlMethodStorageStatus, &sidecarControlStorageParams{Network: self.network()}, false)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) setCap(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error) {
	params := &sidecarControlStorageCapParams{Network: self.network(), Cap: choice, ByteCount: byteCount}
	return self.callStatus(ctx, sidecarControlMethodStorageCap, params, true)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) setFormat2(ctx context.Context, format2 sidecarStorageFormat2) (*SidecarStorageStatus, error) {
	params := &sidecarControlStorageFormat2Params{Network: self.network(), Format2: sidecarControlStorageFormat2Off, Purge: format2.purge, Drop: format2.drop}
	if format2.on {
		params.Format2 = sidecarControlStorageFormat2On
	}
	return self.callStatus(ctx, sidecarControlMethodStorageFormat2, params, true)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) setCache(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error) {
	params := &sidecarControlStorageCacheParams{Network: self.network(), Cache: choice, ByteCount: byteCount}
	return self.callStatus(ctx, sidecarControlMethodStorageCache, params, false)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) keepOffline(ctx context.Context, repoId *Id, keep *bool) (bool, error) {
	params := &sidecarControlStorageKeepParams{Network: self.network(), RepoId: repoId.String()}
	if keep != nil {
		params.Keep = sidecarControlStorageKeepOff
		if *keep {
			params.Keep = sidecarControlStorageKeepOn
		}
	}
	reply := &sidecarControlStorageReply{}
	if err := self.remote.call(ctx, sidecarControlMethodStorageKeep, params, false, reply); err != nil {
		return false, err
	}
	if _, err := reply.answer(); err != nil {
		return false, err
	}
	return reply.KeptOffline, nil
}

// See sidecarStorageBackend: no daemon holds a phone's switch.
func (self *sidecarStorageRemoteBackend) setBackup(ctx context.Context, enabled bool) (*SidecarStorageStatus, error) {
	return nil, &sidecarStorageRefusal{code: sidecarStorageRefused, message: sidecarStorageRefusedBackupHost}
}

// See sidecarStorageBackend. The daemon's own prompt checks presence where the log covers the designation, so the call
// has a session of its own: the shared one answers the app's other calls while the person is asked.
func (self *sidecarStorageRemoteBackend) setStoreIndexer(ctx context.Context, sidecarId *Id, enclaveId *Id, signer SidecarPresenceSigner) (*SidecarStorageStatus, error) {
	params := &sidecarControlStorageDesignateParams{Network: self.network()}
	if sidecarId != nil {
		params.Subject = sidecarId.String()
	}
	if enclaveId != nil {
		params.Enclave = enclaveId.String()
	}
	params.Remove = sidecarId == nil && enclaveId == nil
	reply := &sidecarControlStorageReply{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodStorageDesignate, params, true, reply); err != nil {
		return nil, err
	}
	return reply.answer()
}

// See sidecarStorageBackend: the daemon's job, asked again until it ends. The daemon opens a path alone.
func (self *sidecarStorageRemoteBackend) export(ctx context.Context, dir string, folders SidecarStorageFolders, progress func(*sidecarStorageExport)) (*sidecarStorageExport, error) {
	if folders != nil {
		return nil, &sidecarStorageRefusal{code: sidecarStorageFolder, message: sidecarStorageFoldersRemote}
	}
	params := &sidecarControlStorageFolderParams{Network: self.network(), Dir: dir}
	for {
		reply := &sidecarControlStorageExportReply{}
		if err := self.remote.call(ctx, sidecarControlMethodStorageExport, params, false, reply); err != nil {
			return nil, err
		}
		if err := reply.Refusal.refusal(); err != nil {
			return nil, err
		}
		job := reply.Export
		if job == nil {
			return nil, errSidecarStorageReply
		}
		step := &sidecarStorageExport{
			State: job.State, ObjectCount: job.ObjectCount, ByteCount: job.ByteCount, WrittenByteCount: job.WrittenByteCount,
			KeptByteCount: job.KeptByteCount,
		}
		switch job.State {
		case sidecarStorageExportDone:
			return step, nil
		case sidecarStorageExportFailed:
			if err := job.Refusal.refusal(); err != nil {
				return step, err
			}
			return step, errors.New(job.Error)
		}
		progress(step)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-self.after(self.exportPollInterval):
		}
	}
}

// See sidecarStorageBackend: a whole check answers what the store it brought back waits for, or the refusal of what is
// not built; a check's own refusal its code.
func (self *sidecarStorageRemoteBackend) importExport(ctx context.Context, dir string, folders SidecarStorageFolders) (string, error) {
	if folders != nil {
		return "", &sidecarStorageRefusal{code: sidecarStorageFolder, message: sidecarStorageFoldersRemote}
	}
	reply := &sidecarControlStorageImportReply{}
	params := &sidecarControlStorageImportParams{Network: self.network(), Dir: dir}
	// the daemon reads every object before it restores one, for as long as the export is large
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodStorageImport, params, true, reply); err != nil {
		return "", err
	}
	if err := reply.Refusal.refusal(); err != nil {
		return "", err
	}
	if reply.Import == nil {
		return "", errSidecarStorageReply
	}
	return reply.Restored, nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) giveUpImport(ctx context.Context) error {
	reply := &sidecarControlStorageImportReply{}
	params := &sidecarControlStorageImportParams{Network: self.network(), GiveUp: true}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodStorageImport, params, true, reply); err != nil {
		return err
	}
	return reply.Refusal.refusal()
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) exportLeft(ctx context.Context, dir string) (sidecarStorageLeft, error) {
	reply := &sidecarControlStorageLeftReply{}
	params := &sidecarControlStorageFolderParams{Network: self.network(), Dir: dir}
	// as long as what is left is large; one cut short leaves a part of it in a folder the app can't name
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodStorageLeftExport, params, true, reply); err != nil {
		return sidecarStorageLeft{}, err
	}
	if err := reply.Refusal.refusal(); err != nil {
		return sidecarStorageLeft{}, err
	}
	return sidecarStorageLeft{dir: reply.Dir, unwritten: reply.Unwritten}, nil
}
