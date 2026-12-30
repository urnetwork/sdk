//go:build !ios_extension && !js

// SidecarEvs (§18.5, D-SDK-2; SDK-M8-03, SDK-M10-05): an app's calls on its network's evs repos, each a thin mapping
// onto the core's EvsClient: CreateRepo with its private flag (owner decision 181), ReadHead, ReadVersion, History with
// format 2's states, Write of at most 1 MiB on a file-mode ref with its versioning setting, AddRepoChangeListener,
// VerifiedSince and Erasures, RepoName and SetRepoName, the drop calls (sidecar_evs_drop.go) and a file's erasure (sidecar_evs_erase.go). Tokens are derived and decrypted in the core, so
// nothing here touches a key, and every check the core makes stands behind each call: nothing here skips one, and
// beside its own bounds this layer adds one, D-SDK-29's, before the drop calls reach the core.
//
// Every call answers once, on a Go thread, through its callback: Ok when it did what it asked, else a refusal with
// §18.5's code where one exists and a message for a person, whether the core refused, the Sidecar closed under it,
// its context ended, or the call never left the device. A panic in the core reaches the callback as its error, never
// the app (trace). The codes:
//
//	EVS_GIT_REF             a write to a git-mode ref, which takes writes only through the local tier (§11.7)
//	EVS_TOO_LARGE           a write past WriteMaxByteCount (§18.5's 1 MiB), or a read past ReadMaxByteCount
//	EVS_VERSIONING          a write's versioning argument other than "", "on" or "off", refused before the core; or
//	                        evs's 409 VERSIONING, a caller's error, never retried
//	EVS_NOT_FOUND           a path the head does not hold
//	EVS_ERASED              a committed erasure destroyed a key needed to open the version
//	EVS_DROPPED             ReadVersion of a version a drop took: from its drop's not_before by this device's clock,
//	                        unless the drop is cancelled or refused, nothing fetched (§11.7's states row)
//	EVS_COLLECTED           ReadVersion of a replaced versionless version, whose content evs no longer keeps (§11.9)
//	EVS_LOST                a version whose content was lost with the store that held it: no device that sent the
//	                        repo's history back held it (§11.13's re-seed row)
//	EVS_PROVISIONAL         a version whose content has not come back yet, the history still returning to a store that
//	                        lost it: the call may go again
//	EVS_FORMAT_UNSUPPORTED  a format 2 construct the core refuses, versioning "off" outside the network's format 2 gate
//	                        among them
//	EVS_INVALID             a call the core cannot run: a path that splits into no names, a kind apps do not create,
//	                        a version that is no number
//	EVS_READ_STALE          a read whose head another call of the core raised the device's pin past on each of the
//	                        core's tries, which nothing placed on the pinned history (the core's ErrEvsReadStale): no
//	                        alarm was raised, and the call may go again
//	EVS_DROP_*              the drop calls' own refusals (sidecar_evs_drop.go)
//	EVS_ERASE_*             a file's erasure's own refusals (sidecar_evs_erase.go)
//	EVS_<refusal>           evs's own answer, its refusal code's name less EVS_REFUSAL_: EVS_PATH_CONFLICT, a
//	                        versionless path's 409, surfaced and never retried by rebasing (§11.7); EVS_SCOPE; ...
//	EVS_UNAVAILABLE         the Sidecar closed, or the call's context ended, before an answer
//
// EVS_PREFIX_RULE, the core's ErrEvsPrefixRule with its path and detail (DESIGN-DETAILS 16.7), is EVS1-M6-05's to add
// beside these once the core has it.
//
// A change listener hears each commit the core verified on any ref of its repo once, in order, on a Go thread of its
// own. Its repo is leased (EvsRepo.Subscribe) at the first listener and stays leased while the Sidecar runs, as MCP's
// resources keep theirs, so hints, and on phones wakes, follow the repo. A listener that falls its queue behind hears
// one gap for the repo in place of what it missed, and reads again.
//
// A store the device joins (§7.9) replaces the core's client, so each call goes to the client that runs then, and the
// listeners and their leases move to the new one, each hearing one gap for the repo.
//
// Paths are the person's own and go only between the app and its core on this device: nothing here logs one (I-13).
// Safe for concurrent use.

package sdk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

func init() {
	registerSidecarComponentFactory(SidecarComponentEvs, newSidecarEvsComponent)
}

// What an app's evs calls are held to.
type sidecarEvsSettings struct {
	// The bytes one Write takes: §18.5's 1 MiB. A larger one answers EVS_TOO_LARGE before anything is sent.
	WriteMaxByteCount int
	// The bytes one ReadHead answers with: 4 MiB, under a phone's working set (§18.4's 16 and 32 MiB budgets), since
	// the answer is held whole and copied across the binding once more. A larger file answers EVS_TOO_LARGE, its
	// bytes read no further than the bound.
	ReadMaxByteCount int
	// Changes waiting for one listener's goroutine: 256. Past it a change is not queued, and the listener hears a gap
	// for its repo once its queue has drained.
	ChangeQueueCount int
	// How long after a panic ended the following of the core's replicas it starts again: 10 seconds, so a panic that
	// comes back each time costs little, and a store the device joined meanwhile is heard within it.
	FollowRetryTimeout time.Duration
}

// The defaults, a fresh value each call.
func defaultSidecarEvsSettings() *sidecarEvsSettings {
	return &sidecarEvsSettings{
		WriteMaxByteCount:  1024 * 1024,
		ReadMaxByteCount:   4 * 1024 * 1024,
		ChangeQueueCount:   256,
		FollowRetryTimeout: 10 * time.Second,
	}
}

// The refusal codes this file answers itself (the file's comment). A format value: apps read them.
const (
	sidecarEvsCodeGitRef            = "EVS_GIT_REF"
	sidecarEvsCodeTooLarge          = "EVS_TOO_LARGE"
	sidecarEvsCodeVersioning        = "EVS_VERSIONING"
	sidecarEvsCodeNotFound          = "EVS_NOT_FOUND"
	sidecarEvsCodeDropped           = "EVS_DROPPED"
	sidecarEvsCodeCollected         = "EVS_COLLECTED"
	sidecarEvsCodeLost              = "EVS_LOST"
	sidecarEvsCodeProvisional       = "EVS_PROVISIONAL"
	sidecarEvsCodeErased            = "EVS_ERASED"
	sidecarEvsCodeFormatUnsupported = "EVS_FORMAT_UNSUPPORTED"
	sidecarEvsCodeInvalid           = "EVS_INVALID"
	sidecarEvsCodeUnavailable       = "EVS_UNAVAILABLE"
	sidecarEvsCodePathConflict      = "EVS_PATH_CONFLICT"
	sidecarEvsCodeReadStale         = "EVS_READ_STALE"
	// On Community, the store's holder is another device that cannot be reached now (D-SDK-37): the message is the
	// holder's config device name, which the app shows as "on <holder>, offline", reading again once a storage event
	// says it is back.
	sidecarEvsCodeHolderOffline = "EVS_HOLDER_OFFLINE"
	// A write made while the store's holder is away or full, for which this device has no more room beside the changes
	// that wait and those that weren't saved (sidecar's owner decision 1458). Nothing of it is kept.
	sidecarEvsCodeQueueFull = sidecar.EvsQueueFullCode
	// The repo's prefix write rules hold the path (DESIGN-DETAILS 16.2.7, 16.2.5, 8.2.8; §18.5's {path, detail}): the
	// message carries the detail, one of refused, pending, update, depth, unavailable, base and tag, and the result's
	// Value the path the rules hold, the first file outside the device's prefixes for base and tag, empty where there
	// is none to name. The path is the caller's own and goes into no log (I-13).
	sidecarEvsCodePrefixRule = "EVS_PREFIX_RULE"
)

// Write's Value for a push the write queue holds while the store's holder is away (D-SDK-37; §18.5's Write), a format
// value apps read; it lands once the holder is back. Where a newer version is there, or the store refuses it for good, it
// stays on this device until the person decides (SidecarStorageConflictsViewController), and evs_conflict says so.
const sidecarEvsValueQueued = "queued"

// The kinds CreateRepo takes, as §11.12 names them: the ones an app makes for a person. Owner-bound kinds and the
// network's own repos are made by their components' flows.
var sidecarEvsCreateKinds = map[string]protocol.RepoKind{
	"general": protocol.RepoKind_REPO_KIND_GENERAL,
	"record":  protocol.RepoKind_REPO_KIND_RECORD,
}

// The Sidecar closed, or the call's context ended, before an answer.
var errSidecarEvsUnavailable = errors.New("evs is unavailable: the sidecar closed or the call was cancelled")

// What SidecarEvs asks of the core's evs client: *sidecar.EvsClient through sidecarEvsClientBackend, or a test's.
type sidecarEvsBackend interface {
	// sidecar.EvsClient.CreateRepo, answering the new repo's id.
	CreateRepo(ctx context.Context, args *sidecar.EvsCreateRepoArgs) (sidecar.Id, error)
	// sidecar.EvsRepo.ReadQueued of repoId: ReadHead's answer, or this device's own change where one waits for the holder.
	ReadHead(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error)
	// sidecar.EvsRepo.ReadVersion of repoId.
	ReadVersion(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error)
	// sidecar.EvsRepo.History of repoId.
	History(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs) (*sidecar.EvsHistory, error)
	// sidecar.EvsRepo.Write of repoId.
	Write(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsWriteArgs) (*sidecar.EvsWriteResult, error)
	// sidecar.EvsRepo.Erasures of repoId.
	Erasures(ctx context.Context, repoId sidecar.Id) ([]*sidecar.SidecarErasure, error)
	// sidecar.EvsRepo.PreviewFileErase of repoId.
	PreviewFileErase(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsFileErasePreviewArgs) (*sidecar.EvsFileErasePreview, error)
	// sidecar.EvsRepo.EraseFile of repoId.
	EraseFile(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsFileEraseArgs) (*sidecar.EvsFileErased, error)
	// sidecar.EvsRepo.VerifiedSince of repoId's ref.
	VerifiedSince(repoId sidecar.Id, refId sidecar.Id) time.Time
	// Leases every ref of repoId whole (sidecar.EvsRepo.Subscribe), answering what ends the lease.
	Subscribe(ctx context.Context, repoId sidecar.Id) (func(), error)
	// sidecar.EvsClient.AddRepoChangeListener for repoId.
	AddRepoChangeListener(repoId sidecar.Id, listener sidecar.EvsRepoChangeFunction) func()
	// D-SDK-29's check on this device's newest verified state (sidecar_evs_drop.go): nil when this device may take act
	// on repoId now, else why not, an error that is sidecar.ErrEvsDropRefused.
	MayDrop(repoId sidecar.Id, act sidecarEvsDropAct) error
	// sidecar.EvsRepo.DropHistoryPreview of repoId.
	DropHistoryPreview(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsDropPreviewArgs) (*sidecar.EvsDropPreview, error)
	// sidecar.EvsRepo.DropHistory of repoId.
	DropHistory(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsDropHistoryArgs) (*sidecar.EvsDropHistoryResult, error)
	// sidecar.EvsRepo.CancelDrop of repoId.
	CancelDrop(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsCancelDropArgs) (*sidecar.EvsCancelDropResult, error)
	// repoId's drops on every ref, each named against the paths this device names on main: sidecar.EvsRepo.KnownPaths,
	// then sidecar.EvsRepo.Drops.
	Drops(ctx context.Context, repoId sidecar.Id) ([]*sidecar.EvsDrop, error)
}

// sidecarEvsBackend over the core's client.
type sidecarEvsClientBackend struct {
	client *sidecar.EvsClient
	// The client of the member replica that runs now, nil for none yet: a store the device joined replaces the replica
	// and its client. nil where client is the only one.
	current func() *sidecar.EvsClient
	// Reads a repo that this device still keeps beside the store it uses (sidecar.Sidecar.ReadKeptRepo). nil for a device
	// that is another process's.
	kept func(ctx context.Context, repoId sidecar.Id, read func(repo *sidecar.EvsRepo) error) error
	// D-SDK-29's check (sidecar_evs_drop.go), on the verified state the composition that built client gives it: nil
	// until a host composes one, and every preview, drop and cancel is refused meanwhile.
	dropGate *sidecarEvsDropGate
}

// The client a call goes to: the running replica's, else the first one, whose retired store then refuses the call.
func (self *sidecarEvsClientBackend) evs() *sidecar.EvsClient {
	if self.current != nil {
		if client := self.current(); client != nil {
			return client
		}
	}
	return self.client
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) CreateRepo(ctx context.Context, args *sidecar.EvsCreateRepoArgs) (sidecar.Id, error) {
	repo, err := self.evs().CreateRepo(ctx, args)
	if err != nil {
		return sidecar.Id{}, err
	}
	return repo.RepoId(), nil
}

// A person's call on one repo through client. On a device that was given the repo a moment ago it waits for the repo's
// first key, which another device delivers (sidecar.EvsClient.CallWithFirstKey).
func sidecarEvsWithFirstKey[T any](ctx context.Context, client *sidecar.EvsClient, repoId sidecar.Id, call func(repo *sidecar.EvsRepo) (T, error)) (T, error) {
	var answer T
	err := client.CallWithFirstKey(ctx, repoId, func() error {
		var err error
		answer, err = call(client.Repo(repoId))
		return err
	})
	return answer, err
}

// One of a person's reads. Where the network's log names no such repo, one that this device still keeps of its own is read
// where it is: it waits for its move, or its person left it there (DESIGN §11.13.1).
func sidecarEvsReadWhereItIs[T any](ctx context.Context, backend *sidecarEvsClientBackend, repoId sidecar.Id, read func(repo *sidecar.EvsRepo) (T, error)) (T, error) {
	answer, err := sidecarEvsWithFirstKey(ctx, backend.evs(), repoId, read)
	if backend.kept == nil || !errors.Is(err, sidecar.ErrEvsNoConfig) {
		return answer, err
	}
	var keptAnswer T
	keptErr := backend.kept(ctx, repoId, func(repo *sidecar.EvsRepo) error {
		var err error
		keptAnswer, err = read(repo)
		return err
	})
	if errors.Is(keptErr, sidecar.ErrStorageRepoNotKept) {
		return answer, err
	}
	return keptAnswer, keptErr
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) ReadHead(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error) {
	return sidecarEvsReadWhereItIs(ctx, self, repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsFileInfo, error) {
		return repo.ReadQueued(ctx, args, out)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) ReadVersion(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error) {
	return sidecarEvsReadWhereItIs(ctx, self, repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsFileInfo, error) {
		return repo.ReadVersion(ctx, args, out)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) History(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs) (*sidecar.EvsHistory, error) {
	return sidecarEvsReadWhereItIs(ctx, self, repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsHistory, error) {
		return repo.History(ctx, args)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) Write(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsWriteArgs) (*sidecar.EvsWriteResult, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsWriteResult, error) {
		// a call made again starts over at the content's first byte
		if content, ok := args.Content.(io.Seeker); ok {
			if _, err := content.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
		}
		return repo.Write(ctx, args)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) Erasures(ctx context.Context, repoId sidecar.Id) ([]*sidecar.SidecarErasure, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) ([]*sidecar.SidecarErasure, error) {
		return repo.Erasures(ctx)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) VerifiedSince(repoId sidecar.Id, refId sidecar.Id) time.Time {
	return self.evs().Repo(repoId).VerifiedSince(refId)
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) Subscribe(ctx context.Context, repoId sidecar.Id) (func(), error) {
	subscription, err := self.evs().Repo(repoId).Subscribe(ctx, &sidecar.EvsSubscribeArgs{})
	if err != nil {
		return nil, err
	}
	return subscription.Close, nil
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) AddRepoChangeListener(repoId sidecar.Id, listener sidecar.EvsRepoChangeFunction) func() {
	return self.evs().AddRepoChangeListener(&repoId, listener)
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) MayDrop(repoId sidecar.Id, act sidecarEvsDropAct) error {
	return self.dropGate.check(repoId, act)
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) DropHistoryPreview(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsDropPreviewArgs) (*sidecar.EvsDropPreview, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsDropPreview, error) {
		return repo.DropHistoryPreview(ctx, args)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) DropHistory(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsDropHistoryArgs) (*sidecar.EvsDropHistoryResult, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsDropHistoryResult, error) {
		return repo.DropHistory(ctx, args)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) CancelDrop(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsCancelDropArgs) (*sidecar.EvsCancelDropResult, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsCancelDropResult, error) {
		return repo.CancelDrop(ctx, args)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) Drops(ctx context.Context, repoId sidecar.Id) ([]*sidecar.EvsDrop, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) ([]*sidecar.EvsDrop, error) {
		known, err := repo.KnownPaths(ctx, nil)
		if err != nil {
			return nil, err
		}
		return repo.Drops(ctx, &sidecar.EvsDropsArgs{KnownPaths: known})
	})
}

// Uses the enrolled network's authenticated replica, deferring until the core has adopted its identity.
func newSidecarEvsComponent(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
	replica, err := local.OpenMemberReplica(ctx)
	if errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
	}
	if err != nil {
		return nil, err
	}
	return replica.EvsComponent(), nil
}

// One version of a path (§11.7's history row). json in the C ABI and js.
type SidecarHistoryVersion struct {
	Version       int64 `json:"version"`
	CommitVersion int64 `json:"commit_version"`
	// When its push was signed, in unix milliseconds, and by which sidecar.
	TimeMillis      int64 `json:"time_millis,omitempty"`
	SignerSidecarId *Id   `json:"signer_sidecar_id,omitempty"`
	// The removal that ended the path at this version.
	Removed bool `json:"removed,omitempty"`
	// on (every version kept), off (versionless) or index (the search index's own, §11.14); format 1's are all on.
	Versioning string `json:"versioning"`
	// kept; collected, a replaced versionless version evs no longer keeps; drop_pending, a version a drop lists,
	// readable until DropNotBeforeMillis; dropped, from then on, nothing of it fetched (§11.7's states row, §11.9). A
	// drop never takes the head, and a drop a hold defers reads dropped like any other (owner decision 184). After a
	// store was lost: lost, no device that sent the history back held the version's content; provisional, it may still
	// come, the history not all back.
	State string `json:"state"`
	// For drop_pending and dropped: the drop that lists the version, and its window's end in unix milliseconds, which
	// an app shows as "drop pending until <time>" and CancelDrop names.
	DropId              *Id   `json:"drop_id,omitempty"`
	DropNotBeforeMillis int64 `json:"drop_not_before_millis,omitempty"`
}

// A path's versions, newest first.
type SidecarHistoryVersionList struct {
	exportedList[*SidecarHistoryVersion]
}

// An empty list.
func NewSidecarHistoryVersionList() *SidecarHistoryVersionList {
	return &SidecarHistoryVersionList{
		exportedList: *newExportedList[*SidecarHistoryVersion](),
	}
}

// One History call's terminal answer. json in the C ABI and js.
type SidecarHistory struct {
	Ok       bool                       `json:"ok"`
	Versions *SidecarHistoryVersionList `json:"versions,omitempty"`
	// The ref's head the walk verified.
	HeadVersion int64  `json:"head_version,omitempty"`
	Code        string `json:"code,omitempty"`
	Message     string `json:"message,omitempty"`
}

// Answers a History call once.
type SidecarHistoryCallback connect.ApiCallback[*SidecarHistory]

// A repo's erasures.
type SidecarErasureList struct {
	exportedList[*SidecarErasure]
}

// An empty list.
func NewSidecarErasureList() *SidecarErasureList {
	return &SidecarErasureList{
		exportedList: *newExportedList[*SidecarErasure](),
	}
}

// One Erasures call's terminal answer. json in the C ABI and js.
type SidecarErasures struct {
	Ok       bool                `json:"ok"`
	Erasures *SidecarErasureList `json:"erasures,omitempty"`
	// The words an app shows beside every list of holders: the copies no device reports (§11.12's holders row).
	UnknownCopies string `json:"unknown_copies,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
}

// Answers an Erasures call once.
type SidecarErasuresCallback connect.ApiCallback[*SidecarErasures]

// One commit a repo saw, or a gap. json in the C ABI and js.
type SidecarRepoChange struct {
	RepoId *Id `json:"repo_id"`
	// The ref, nil for a listener's own gap.
	RefId *Id `json:"ref_id,omitempty"`
	// The ref version the commit landed at; on the core's gap, the head's.
	Version         int64 `json:"version,omitempty"`
	PushId          *Id   `json:"push_id,omitempty"`
	SignerSidecarId *Id   `json:"signer_sidecar_id,omitempty"`
	// Which commits came between is not known: read the repo again.
	Gap bool `json:"gap,omitempty"`
	// The push moved the ref's path epoch.
	PathEpoch bool `json:"path_epoch,omitempty"`
}

// App-implemented: called on a Go thread with each change, in order.
type SidecarRepoChangeListener interface {
	RepoChanged(change *SidecarRepoChange)
}

// One network's evs for an app. Safe for concurrent use.
type SidecarEvs struct {
	ctx      context.Context
	cancel   context.CancelFunc
	backend  sidecarEvsBackend
	settings *sidecarEvsSettings
	// The stock component only serves the enrolled member after its anchor has verified.
	core *sidecar.Sidecar
	// The member replica that runs now, nil between two, and a signal for the next change; nil where nothing replaces
	// the backend's client. A store the device joins replaces it, and the listeners and leases follow (followReplica).
	watchReplica func() (any, <-chan struct{})
	followOnce   sync.Once

	stateLock sync.Mutex
	// counts the replicas the listeners were bound to, so a lease taken on one that has gone is taken again
	bindingCount uint64
	// each repo's lease, taken at its first listener and ended at close
	repoIdLeases map[sidecar.Id]func()
	// repos whose lease is being taken
	leasingRepoIds map[sidecar.Id]bool
	// each listener's delivery, ended at close
	dispatches map[*sidecarRepoChangeDispatch]bool
	closed     bool
	// told once a lease's goroutine has kept or dropped the lease: a test's hook, nil otherwise
	leaseSettled func(repoId sidecar.Id, kept bool)
}

// A SidecarEvs on backend until ctx ends or close.
func newSidecarEvs(ctx context.Context, backend sidecarEvsBackend, settings *sidecarEvsSettings) *SidecarEvs {
	// whoever calls it waits for the answer at this app
	cancelCtx, cancel := context.WithCancel(sidecar.WithHolderWait(ctx))
	return &SidecarEvs{
		ctx:            cancelCtx,
		cancel:         cancel,
		backend:        backend,
		settings:       settings,
		repoIdLeases:   map[sidecar.Id]func(){},
		leasingRepoIds: map[sidecar.Id]bool{},
		dispatches:     map[*sidecarRepoChangeDispatch]bool{},
	}
}

// Ends every lease and listener: no change reaches a listener after it returns, and a call in flight answers
// EVS_UNAVAILABLE. Safe to call again.
func (self *SidecarEvs) close() {
	leases, dispatches := func() ([]func(), []*sidecarRepoChangeDispatch) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil, nil
		}
		self.closed = true
		leases := []func(){}
		for _, endLease := range self.repoIdLeases {
			leases = append(leases, endLease)
		}
		dispatches := []*sidecarRepoChangeDispatch{}
		for dispatch := range self.dispatches {
			dispatches = append(dispatches, dispatch)
		}
		clear(self.repoIdLeases)
		clear(self.dispatches)
		return leases, dispatches
	}()
	for _, dispatch := range dispatches {
		dispatch.close()
	}
	self.cancel()
	for _, endLease := range leases {
		endLease()
	}
}

// The attached EVS client, with drop operations judged against the live verified config and identity.
func (self *Sidecar) GetEvs() *SidecarEvs {
	evs, err := traceWithReturn(func() *SidecarEvs {
		component, ok := self.component(SidecarComponentEvs).(*sidecar.EvsComponent)
		if !ok || component == nil {
			return nil
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil
		}
		if self.evs == nil {
			backend := &sidecarEvsClientBackend{client: component.Client()}
			if local := self.local; local != nil {
				backend.kept = local.ReadKeptRepo
				backend.current = func() *sidecar.EvsClient {
					if replica := local.MemberReplica(); replica != nil {
						return replica.ComponentEvs()
					}
					return nil
				}
				backend.dropGate = newSidecarEvsDropGate(func() sidecar.GkmAuthView {
					if follower := local.ConfigFollower(); follower != nil {
						if config := follower.Client(); config != nil {
							if state := config.State(); state != nil {
								return state
							}
						}
					}
					return nil
				}, local.Identity, time.Now)
			}
			self.evs = newSidecarEvs(self.ctx, backend, self.evsSettings)
			self.evs.core = self.local
			if local := self.local; local != nil {
				self.evs.watchReplica = func() (any, <-chan struct{}) {
					replica, changed := local.WatchMemberReplica()
					if replica == nil {
						return nil, changed
					}
					return replica, changed
				}
			}
		}
		return self.evs
	})
	if err != nil {
		return nil
	}
	return evs
}

// Runs call on a goroutine of its own and answers callback once with what it answers, or with call's panic as the
// error.
func sidecarEvsAnswer[T any](call func() T, callback connect.ApiCallback[T]) {
	go func() {
		result, err := traceWithReturnError(func() (T, error) {
			return call(), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// The call's context: the SidecarEvs's, which close ends. While the device changes over to another store it waits for
// that store's clients, so it is for a call's own goroutine.
func (self *SidecarEvs) callCtx() (context.Context, error) {
	if self.core != nil {
		if err := self.core.AwaitStoreClients(self.ctx); err != nil && self.ctx.Err() == nil {
			return nil, err
		}
	}
	return self.callCtxNow()
}

// callCtx with no wait, for a listener.
func (self *SidecarEvs) callCtxNow() (context.Context, error) {
	if err := self.ctx.Err(); err != nil {
		return nil, errSidecarEvsUnavailable
	}
	if self.core != nil {
		replica := self.core.MemberReplica()
		if replica == nil || replica.Evs() == nil {
			return nil, sidecar.ErrEvsNoConfig
		}
	}
	return self.ctx, nil
}

// §18.5's code and the message for err (the file's comment): "" for an error with no code. The core's own refusals
// come before evs's answer they may wrap: a drop that went stale on a 409 is EVS_DROP_STALE, not the 409.
func sidecarEvsCodeOf(err error) string {
	var conflict *sidecar.EvsPathConflictError
	switch {
	case err == nil:
		return ""
	case sidecar.EvsForkFound(err):
		// no code, and the message says what was found: a read that a slow answer ended beside it is not just unavailable
		return ""
	case errors.Is(err, errSidecarEvsUnavailable), errors.Is(err, sidecar.ErrSidecarClosed),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, sidecar.ErrEvsFirstKeyWaits):
		return sidecarEvsCodeUnavailable
	}
	if _, offline := sidecar.EvsHolderOfflineOf(err); offline {
		return sidecarEvsCodeHolderOffline
	}
	if code := sidecarEvsFileEraseCodeOf(err); code != "" {
		return code
	}
	if code := sidecarEvsFormat2CodeOf(err); code != "" {
		return code
	}
	switch {
	case errors.Is(err, sidecar.ErrEvsQueueFull):
		return sidecarEvsCodeQueueFull
	case errors.Is(err, sidecar.ErrEvsGitRef):
		return sidecarEvsCodeGitRef
	case errors.Is(err, sidecar.ErrEvsErased):
		return sidecarEvsCodeErased
	case errors.Is(err, sidecar.ErrEvsPathAbsent):
		return sidecarEvsCodeNotFound
	case errors.Is(err, sidecar.ErrEvsFormatUnsupported):
		return sidecarEvsCodeFormatUnsupported
	case errors.Is(err, sidecar.ErrEvsReadStale):
		return sidecarEvsCodeReadStale
	case errors.As(err, &conflict):
		return sidecarEvsCodePathConflict
	case errors.Is(err, sidecar.ErrEvsPrefixRule), errors.Is(err, sidecar.ErrAclPrefixRule):
		// the planner's and a reader's, and publish's with its details base and tag (QD-801)
		return sidecarEvsCodePrefixRule
	}
	if refusal, ok := sidecar.EvsErrorOf(err); ok && refusal.Code != protocol.EvsRefusalCode_EVS_REFUSAL_CODE_UNSPECIFIED {
		return "EVS_" + strings.TrimPrefix(refusal.Code.String(), "EVS_REFUSAL_")
	}
	if errors.Is(err, sidecar.ErrEvsWriteInvalid) {
		return sidecarEvsCodeInvalid
	}
	return ""
}

// A refusal's message, for a person.
func sidecarEvsMessageOf(err error) string {
	if sidecar.EvsForkFound(err) {
		// what was found, whatever ended the read beside it: the holder's name alone would say that a store that showed two
		// histories is only away
		return err.Error()
	}
	if errors.Is(err, sidecar.ErrEvsErased) {
		return "this version was erased"
	}
	if errors.Is(err, sidecar.ErrEvsContentLost) {
		return "this version was lost with the server that kept it, and no device had a copy"
	}
	if errors.Is(err, sidecar.ErrEvsContentProvisional) {
		return "this version is still being brought back: try again later"
	}
	if errors.Is(err, sidecar.ErrEvsFirstKeyWaits) {
		return "this device has no key of the repo yet, and waits for another of your network's devices to give it one; try again in a moment"
	}
	if offline, ok := sidecar.EvsHolderOfflineOf(err); ok && offline.Moving {
		// the holder is there, and its name alone would say that it is away (§11.13.1's joined row)
		return "this repo is still moving to the hosted store; try again once it has moved"
	}
	if offline, ok := sidecar.EvsHolderOfflineOf(err); ok && offline.Holder != "" {
		// the holder's name alone, which the app shows as "on <holder>, offline" (D-SDK-37); never its id
		return offline.Holder
	}
	return err.Error()
}

// The repo an *Id names, or an error for none.
func sidecarEvsRepoIdOf(repoId *Id) (sidecar.Id, error) {
	if repoId == nil {
		return sidecar.Id{}, fmt.Errorf("%w: no repo", sidecar.ErrEvsWriteInvalid)
	}
	return sidecar.Id(repoId.id), nil
}

// Makes a repo of kind, general or record, named displayName for its directory, and answers its repo_id in the
// result's Value (§11.12). In a team network the repo is announced at creation unless private, which writes the
// directory's private marker instead (owner decision 181; the core's RepoCreated and PrivateCreate).
func (self *SidecarEvs) CreateRepo(kind string, displayName string, private bool, callback SidecarResultCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarResult {
			ctx, err := self.callCtx()
			if err != nil {
				return sidecarEvsResultOf("", err)
			}
			repoKind, ok := sidecarEvsCreateKinds[kind]
			if !ok {
				return &SidecarResult{Code: sidecarEvsCodeInvalid, Message: fmt.Sprintf("an app makes general or record repos, not %q", kind)}
			}
			repoId, err := self.backend.CreateRepo(ctx, &sidecar.EvsCreateRepoArgs{
				Kind:        repoKind,
				DisplayName: displayName,
				Private:     private,
			})
			if err != nil {
				return sidecarEvsResultOf("", err)
			}
			return sidecarEvsResultOf(repoId.String(), nil)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// The name the network's encrypted config gives the repo (§11.12), empty where it gives none, and before this device
// has read the config.
func (self *SidecarEvs) RepoName(repoId *Id) string {
	name, _ := traceWithReturn(func() string {
		if repoId == nil || self.core == nil {
			return ""
		}
		names, _ := self.core.RepoNames()
		return names[sidecar.Id(repoId.Bytes())]
	})
	return name
}

// Names the repo for everyone who reads the network's config, or takes its name back with an empty one: the person's
// confirmed act on an Owner's or Admin's device, answered once the config that holds it is published. A name decides
// nothing, and no server is sent one. EVS_INVALID for a name that is no single line of at most 128 bytes.
func (self *SidecarEvs) SetRepoName(repoId *Id, name string, callback SidecarResultCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarResult {
			ctx, err := self.callCtx()
			if err != nil {
				return sidecarEvsResultOf("", err)
			}
			if repoId == nil {
				return &SidecarResult{Code: sidecarEvsCodeInvalid, Message: "no repo to name"}
			}
			if self.core == nil {
				return sidecarEvsResultOf("", errSidecarEvsUnavailable)
			}
			err = self.core.SetRepoNames(ctx, map[sidecar.Id]string{sidecar.Id(repoId.Bytes()): name}, sidecar.SidecarActConfirmed)
			if errors.Is(err, sidecar.ErrConfigRepoNameInvalid) {
				return &SidecarResult{Code: sidecarEvsCodeInvalid, Message: err.Error()}
			}
			return sidecarEvsResultOf("", err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// A SidecarResult for a call that answered value or err: sidecarResultOf's, with §18.5's EVS_ code where err has one,
// and for EVS_PREFIX_RULE the path the rules hold in Value, what the refusal names.
func sidecarEvsResultOf(value string, err error) *SidecarResult {
	result := sidecarResultOf(value, err)
	if err != nil && result.Code == "" {
		result.Code = sidecarEvsCodeOf(err)
	}
	if result.Code == sidecarEvsCodeErased || result.Code == sidecarEvsCodeLost || result.Code == sidecarEvsCodeProvisional || result.Code == sidecarEvsCodeHolderOffline || errors.Is(err, sidecar.ErrEvsFirstKeyWaits) {
		result.Message = sidecarEvsMessageOf(err)
	}
	if err != nil && result.Code == sidecarEvsCodePrefixRule {
		result.Value = sidecarEvsPrefixRulePath(err)
	}
	return result
}

// The path an EVS_PREFIX_RULE names, the planner's or a reader's and publish's alike, empty for none.
func sidecarEvsPrefixRulePath(err error) string {
	var evsErr *sidecar.EvsPrefixRuleError
	var aclErr *sidecar.AclPrefixRuleError
	switch {
	case errors.As(err, &evsErr):
		return evsErr.Path
	case errors.As(err, &aclErr):
		return aclErr.Path
	}
	return ""
}

// A writer that keeps at most maxByteCount bytes and refuses the write past them, so a read stops at the bound.
type sidecarEvsBoundedBuffer struct {
	buffer       bytes.Buffer
	maxByteCount int
	over         bool
}

func (self *sidecarEvsBoundedBuffer) Write(p []byte) (int, error) {
	if self.maxByteCount-self.buffer.Len() < len(p) {
		self.over = true
		return 0, fmt.Errorf("a file past %d bytes", self.maxByteCount)
	}
	return self.buffer.Write(p)
}

// Reads path's newest version on repoId's main ref (§11.9, §18.5): its bytes, verified against their signed statement
// in the core, which derives the tokens and decrypts. A versionless file replaced mid-read is read again from the new
// head there (§11.7). A file past ReadMaxByteCount answers EVS_TOO_LARGE. While a change this device made to path waits
// for the store's holder, the answer is that change, Queued (D-SDK-37).
func (self *SidecarEvs) ReadHead(repoId *Id, path string, callback SidecarBytesCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarBytes {
			// away from the holder, content the cache lacks answers EVS_HOLDER_OFFLINE at once, never waits (D-SDK-37)
			return self.read(repoId, &sidecar.EvsReadArgs{Path: path, NoWait: true}, self.backend.ReadHead)
		}, connect.ApiCallback[*SidecarBytes](callback))
	})
}

// Reads an older version of path on repoId's main ref by its number (§18.5, §11.9), verified and reconstructed in the
// core as ReadHead's is. A version a drop lists reads as any other until its drop's not_before by this device's
// clock, History naming that time, and from then on answers EVS_DROPPED with nothing fetched, unless the drop is
// cancelled or evs reports it refused; the head is never one (§11.7's states row). A replaced versionless version
// answers EVS_COLLECTED, after the core's fresh read shows its replacement. A version below 1 answers EVS_INVALID.
func (self *SidecarEvs) ReadVersion(repoId *Id, path string, version int64, callback SidecarBytesCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarBytes {
			if version < 1 {
				return &SidecarBytes{Code: sidecarEvsCodeInvalid, Message: fmt.Sprintf("version %d names no version: the first is 1", version)}
			}
			return self.read(repoId, &sidecar.EvsReadArgs{Path: path, Version: uint64(version), NoWait: true}, self.backend.ReadVersion)
		}, connect.ApiCallback[*SidecarBytes](callback))
	})
}

// One read's answer through read, its bytes held to ReadMaxByteCount.
func (self *SidecarEvs) read(
	repoId *Id,
	args *sidecar.EvsReadArgs,
	read func(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error),
) *SidecarBytes {
	refuse := func(err error) *SidecarBytes {
		return &SidecarBytes{Code: sidecarEvsCodeOf(err), Message: sidecarEvsMessageOf(err)}
	}
	ctx, err := self.callCtx()
	if err != nil {
		return refuse(err)
	}
	coreRepoId, err := sidecarEvsRepoIdOf(repoId)
	if err != nil {
		return refuse(err)
	}
	out := &sidecarEvsBoundedBuffer{maxByteCount: self.settings.ReadMaxByteCount}
	info, err := read(ctx, coreRepoId, args, out)
	if out.over {
		return &SidecarBytes{Code: sidecarEvsCodeTooLarge, Message: fmt.Sprintf("the file is larger than the %d bytes an app reads at once", self.settings.ReadMaxByteCount)}
	}
	if err != nil {
		return refuse(err)
	}
	if info.Queued != nil {
		return &SidecarBytes{Ok: true, Data: out.buffer.Bytes(), Queued: true}
	}
	return &SidecarBytes{
		Ok:              true,
		Data:            out.buffer.Bytes(),
		Version:         int64(info.Version),
		CommitVersion:   int64(info.CommitVersion),
		TimeMillis:      sidecarMillisOf(info.Time),
		SignerSidecarId: newId([16]byte(info.SignerSidecarId)),
	}
}

// Each version of path on repoId's main ref, newest first (§11.7, §11.9): its time, signer, versioning and state,
// kept, collected, drop_pending, dropped, lost or provisional, the core judging a listed version against its drop's not_before on this
// device's clock; a dropped version keeps its row, its content gone.
func (self *SidecarEvs) History(repoId *Id, path string, callback SidecarHistoryCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarHistory {
			refuse := func(err error) *SidecarHistory {
				return &SidecarHistory{Code: sidecarEvsCodeOf(err), Message: sidecarEvsMessageOf(err)}
			}
			ctx, err := self.callCtx()
			if err != nil {
				return refuse(err)
			}
			coreRepoId, err := sidecarEvsRepoIdOf(repoId)
			if err != nil {
				return refuse(err)
			}
			history, err := self.backend.History(ctx, coreRepoId, &sidecar.EvsReadArgs{Path: path})
			if err != nil {
				return refuse(err)
			}
			versions := NewSidecarHistoryVersionList()
			for _, version := range history.Versions {
				versions.Add(sidecarHistoryVersionOf(version))
			}
			return &SidecarHistory{Ok: true, Versions: versions, HeadVersion: int64(history.HeadVersion)}
		}, connect.ApiCallback[*SidecarHistory](callback))
	})
}

// The bound row of one of the core's history versions: its state as the core judged it on this device's clock, and
// for a version a drop lists, that drop and its window's end.
func sidecarHistoryVersionOf(version *sidecar.EvsHistoryVersion) *SidecarHistoryVersion {
	row := &SidecarHistoryVersion{
		Version:         int64(version.Version),
		CommitVersion:   int64(version.CommitVersion),
		TimeMillis:      sidecarMillisOf(version.Time),
		SignerSidecarId: newId([16]byte(version.SignerSidecarId)),
		Removed:         version.Removed,
		Versioning:      sidecarEvsVersioningOf(version.Versioning),
		State:           version.State,
	}
	if version.State == sidecar.EvsVersionStateDropPending || version.State == sidecar.EvsVersionStateDropped {
		if version.DropId != (sidecar.Id{}) {
			row.DropId = newId([16]byte(version.DropId))
		}
		row.DropNotBeforeMillis = sidecarMillisOf(version.DropNotBefore)
	}
	return row
}

// The versioning settings a version carries (§11.7), as §18.5 names them.
const (
	sidecarEvsVersioningOn    = "on"
	sidecarEvsVersioningOff   = "off"
	sidecarEvsVersioningIndex = "index"
)

// A version's versioning as §18.5 names it: the core's 0 is on, 1 off and 2 the search index's own; a value no format
// gives reads as off, which claims no version is kept.
func sidecarEvsVersioningOf(versioning uint32) string {
	switch versioning {
	case 0:
		return sidecarEvsVersioningOn
	case 2:
		return sidecarEvsVersioningIndex
	}
	return sidecarEvsVersioningOff
}

// Writes data to path on repoId's main ref, a file-mode ref (§11.7, §18.5): at most WriteMaxByteCount bytes, in one
// push, the result naming the path's new version in Value. versioning is "", "on" or "off": "" keeps the path's and
// gives a new path its rules' setting, "on" keeps every version and "off" makes the path versionless (owner decision
// 167), which the core refuses EVS_FORMAT_UNSUPPORTED outside the network's format 2 gate; any other value answers
// EVS_VERSIONING before the core sees it. A git-mode ref answers EVS_GIT_REF, and a versionless path's 409 comes back
// as EVS_PATH_CONFLICT, never retried by rebasing: the loser's content would replace the winner's with no history to
// recover it (§11.7's writers row).
func (self *SidecarEvs) Write(repoId *Id, path string, data []byte, versioning string, callback SidecarResultCallback) {
	trace(func() {
		// the bytes are the caller's to reuse once Write returns
		dataCopy := bytes.Clone(data)
		sidecarEvsAnswer(func() *SidecarResult {
			ctx, err := self.callCtx()
			if err != nil {
				return sidecarEvsResultOf("", err)
			}
			switch versioning {
			case sidecar.EvsVersioningKeepSetting, sidecar.EvsVersioningOn, sidecar.EvsVersioningOff:
			default:
				return &SidecarResult{Code: sidecarEvsCodeVersioning, Message: fmt.Sprintf("a write's versioning is \"\", \"on\" or \"off\", not %q", versioning)}
			}
			if self.settings.WriteMaxByteCount < len(dataCopy) {
				return &SidecarResult{Code: sidecarEvsCodeTooLarge, Message: fmt.Sprintf("an app writes at most %d bytes at once", self.settings.WriteMaxByteCount)}
			}
			coreRepoId, err := sidecarEvsRepoIdOf(repoId)
			if err != nil {
				return sidecarEvsResultOf("", err)
			}
			result, err := self.backend.Write(ctx, coreRepoId, &sidecar.EvsWriteArgs{
				Path:       path,
				Content:    bytes.NewReader(dataCopy),
				Size:       int64(len(dataCopy)),
				Versioning: versioning,
			})
			if err != nil {
				return sidecarEvsResultOf("", err)
			}
			if result.Queued != nil {
				// the holder is away: the write queue holds the push until it is back (D-SDK-37)
				return sidecarEvsResultOf(sidecarEvsValueQueued, nil)
			}
			return sidecarEvsResultOf(strconv.FormatUint(result.PathVersion, 10), nil)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// Each erasure repoId's erasure sets list or this device runs (§5.4's SidecarErasure, §11.12, §11.13's wait row).
func (self *SidecarEvs) Erasures(repoId *Id, callback SidecarErasuresCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarErasures {
			refuse := func(err error) *SidecarErasures {
				return &SidecarErasures{Code: sidecarEvsCodeOf(err), Message: sidecarEvsMessageOf(err)}
			}
			ctx, err := self.callCtx()
			if err != nil {
				return refuse(err)
			}
			coreRepoId, err := sidecarEvsRepoIdOf(repoId)
			if err != nil {
				return refuse(err)
			}
			erasures, err := self.backend.Erasures(ctx, coreRepoId)
			if err != nil {
				return refuse(err)
			}
			list := NewSidecarErasureList()
			for _, erasure := range erasures {
				list.Add(sidecarErasureOf(erasure))
			}
			return &SidecarErasures{Ok: true, Erasures: list, UnknownCopies: sidecar.SidecarErasureUnknownCopies}
		}, connect.ApiCallback[*SidecarErasures](callback))
	})
}

// Calls listener with each commit the core verifies on any ref of repoId, once each, in order, on a Go thread, until
// the answer closes (the file's comment). The repo is leased at its first listener.
func (self *SidecarEvs) AddRepoChangeListener(repoId *Id, listener SidecarRepoChangeListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if repoId == nil || listener == nil {
			return newSub(func() {})
		}
		coreRepoId := sidecar.Id(repoId.id)
		dispatch := newSidecarRepoChangeDispatch(self.ctx, coreRepoId, listener, self.settings.ChangeQueueCount)
		added := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return false
			}
			self.dispatches[dispatch] = true
			return true
		}()
		if !added {
			dispatch.close()
			return newSub(func() {})
		}
		self.follow()
		self.listen(dispatch)
		self.lease(coreRepoId)
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				dispatch.close()
				dispatch.setRemove(nil)
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.dispatches, dispatch)
			})
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// When this device last took repoId's ref at its newest version with the versions between unchecked, more than it reads
// to catch up (§11.9), in unix milliseconds: evs_gap's time, read later. 0 when it checked every version, or never read
// the ref.
func (self *SidecarEvs) VerifiedSince(repoId *Id, refId *Id) int64 {
	since, err := traceWithReturn(func() int64 {
		if repoId == nil || refId == nil {
			return 0
		}
		return sidecarMillisOf(self.backend.VerifiedSince(sidecar.Id(repoId.id), sidecar.Id(refId.id)))
	})
	if err != nil {
		return 0
	}
	return since
}

// Hears repoId's changes from the client that runs now for dispatch, in place of the one it heard before.
func (self *SidecarEvs) listen(dispatch *sidecarRepoChangeDispatch) {
	dispatch.setRemove(self.backend.AddRepoChangeListener(dispatch.repoId, func(change *sidecar.EvsRepoChange) {
		if _, err := self.callCtxNow(); err == nil {
			dispatch.offer(change)
		}
	}))
}

// Follows the member replica from the first listener on: a store the device joins runs its content under a new replica,
// and a listener left on the old one would hear nothing more.
func (self *SidecarEvs) follow() {
	if self.watchReplica == nil {
		return
	}
	self.followOnce.Do(func() {
		// a first look that panics uses up the once all the same, so the following begins with no replica: it moves every
		// listener to the one it finds, with a gap
		var bound any
		connect.HandleError(func() {
			bound, _ = self.watchReplica()
		})
		go func() {
			// a panic ends neither the app nor the following. Which listeners had moved by then is not known, so it starts
			// again from the first replica: each listener moves to the one that runs by then, with a gap
			for connect.HandleError(func() {
				self.followReplica(bound)
			}) != nil {
				select {
				case <-self.ctx.Done():
					return
				case <-time.After(self.settings.FollowRetryTimeout):
				}
			}
		}()
	})
}

// Moves every listener and lease to each new replica, with a gap for what came between, and takes a lease that failed
// again as the replica changes, until ctx ends.
func (self *SidecarEvs) followReplica(bound any) {
	for {
		current, changed := self.watchReplica()
		if current != nil {
			moved := current != bound
			bound = current
			dispatches, leases := func() ([]*sidecarRepoChangeDispatch, []func()) {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				leases := []func(){}
				if moved {
					self.bindingCount += 1
					for _, endLease := range self.repoIdLeases {
						leases = append(leases, endLease)
					}
					clear(self.repoIdLeases)
				}
				return slices.Collect(maps.Keys(self.dispatches)), leases
			}()
			for _, endLease := range leases {
				endLease()
			}
			for _, dispatch := range dispatches {
				if moved {
					self.listen(dispatch)
					dispatch.offerGap()
				}
				self.lease(dispatch.repoId)
			}
		}
		select {
		case <-self.ctx.Done():
			return
		case <-changed:
		}
	}
}

// Takes repoId's lease once, on a goroutine of its own, since a lease answers once evs did: kept until close. A lease
// that fails is taken again at the repo's next listener.
func (self *SidecarEvs) lease(repoId sidecar.Id) {
	binding, leasing := func() (uint64, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.leasingRepoIds[repoId] || self.repoIdLeases[repoId] != nil {
			return 0, false
		}
		self.leasingRepoIds[repoId] = true
		return self.bindingCount, true
	}()
	if !leasing {
		return
	}
	go func() {
		endLease, err := traceWithReturnError(func() (func(), error) {
			if self.core != nil {
				follower := self.core.ConfigFollower()
				if follower == nil {
					return nil, sidecar.ErrEvsNoConfig
				}
				if _, err := follower.WaitStanding(self.ctx); err != nil {
					return nil, err
				}
			}
			ctx, err := self.callCtx()
			if err != nil {
				return nil, err
			}
			return self.backend.Subscribe(ctx, repoId)
		})
		moved := false
		kept, settled := func() (bool, func(sidecar.Id, bool)) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			delete(self.leasingRepoIds, repoId)
			if binding != self.bindingCount && !self.closed {
				moved = true
				return false, nil
			}
			if err != nil || endLease == nil || self.closed {
				return false, self.leaseSettled
			}
			self.repoIdLeases[repoId] = endLease
			return true, self.leaseSettled
		}()
		if !kept && err == nil && endLease != nil {
			endLease()
		}
		if settled != nil {
			settled(repoId, kept)
		}
		if moved {
			// the client it was taken on went meanwhile
			self.lease(repoId)
		}
	}()
}

// One listener's delivery: the core's callback offers each change with zero wait, and one goroutine calls the
// listener in order, under trace. Safe for concurrent use.
type sidecarRepoChangeDispatch struct {
	ctx      context.Context
	cancel   context.CancelFunc
	repoId   sidecar.Id
	listener SidecarRepoChangeListener
	changes  chan *SidecarRepoChange
	// changes not queued, owed as one gap once the queue drains
	missed atomic.Bool
	// set by close: no listener call starts after it
	closed atomic.Bool

	removeLock sync.Mutex
	// takes this delivery off the client it hears, nil for none
	remove func()
}

// Keeps remove, what takes this delivery off the client it hears now, and takes it off the one before. A closed
// delivery keeps none.
func (self *sidecarRepoChangeDispatch) setRemove(remove func()) {
	removes := func() []func() {
		self.removeLock.Lock()
		defer self.removeLock.Unlock()
		before := self.remove
		self.remove = remove
		if self.closed.Load() {
			self.remove = nil
			return []func(){before, remove}
		}
		return []func(){before}
	}()
	for _, remove := range removes {
		if remove != nil {
			remove()
		}
	}
}

// Offers a gap with no ref: what this delivery missed is not known, so its app reads the repo again.
func (self *sidecarRepoChangeDispatch) offerGap() {
	select {
	case self.changes <- &SidecarRepoChange{RepoId: newId([16]byte(self.repoId)), Gap: true}:
	default:
		self.missed.Store(true)
	}
}

// A delivery running until ctx ends or close.
func newSidecarRepoChangeDispatch(ctx context.Context, repoId sidecar.Id, listener SidecarRepoChangeListener, queueCount int) *sidecarRepoChangeDispatch {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &sidecarRepoChangeDispatch{
		ctx:      cancelCtx,
		cancel:   cancel,
		repoId:   repoId,
		listener: listener,
		changes:  make(chan *SidecarRepoChange, max(1, queueCount)),
	}
	go self.run()
	return self
}

// The core's callback, on its subscriber's goroutine: a bound copy of change offered with zero wait, or a gap owed
// when the queue is full.
func (self *sidecarRepoChangeDispatch) offer(change *sidecar.EvsRepoChange) {
	if self.closed.Load() || change.RepoId != self.repoId {
		return
	}
	bound := &SidecarRepoChange{
		RepoId:    newId([16]byte(change.RepoId)),
		RefId:     newId([16]byte(change.RefId)),
		Version:   int64(change.Version),
		Gap:       change.Gap,
		PathEpoch: change.PathEpoch,
	}
	if !change.Gap {
		bound.PushId = newId([16]byte(change.PushId))
		bound.SignerSidecarId = newId([16]byte(change.SignerSidecarId))
	}
	select {
	case self.changes <- bound:
	default:
		self.missed.Store(true)
	}
}

// Delivers queued changes in order until ctx ends, then the gap a full queue owed, once the queue has drained.
func (self *sidecarRepoChangeDispatch) run() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case change := <-self.changes:
			self.deliver(change)
		}
		if len(self.changes) == 0 && self.missed.Swap(false) {
			self.deliver(&SidecarRepoChange{RepoId: newId([16]byte(self.repoId)), Gap: true})
		}
	}
}

// Calls the listener with change, unless closed.
func (self *sidecarRepoChangeDispatch) deliver(change *SidecarRepoChange) {
	if self.closed.Load() {
		return
	}
	trace(func() {
		self.listener.RepoChanged(change)
	})
}

// Ends delivery without waiting, so a listener may call it: no listener call starts after it returns.
func (self *sidecarRepoChangeDispatch) close() {
	self.closed.Store(true)
	self.cancel()
}
