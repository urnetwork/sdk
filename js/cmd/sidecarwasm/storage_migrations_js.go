//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The storage screen's moves on ur.io (sidecar §18.8's requests, §11.13.1's migration engine; D-SDK-33): once the
// network has a store indexer, the island this browser holds moves into it as an app's does, by the core's own jobs
// (StorageMigrationJobs), which go on after the request and from their record once a page is open again. A store another
// device holds has its moves listed and driven on that holder.
//
//	app_storage_migrations  the moves this member may see, with what each needs of the person
//	app_storage_migrate     starts migration, into destination where it offers several; again, it approves the review
//	                        the inventory asked for
//	app_storage_answer      one clash's answer, one of its choices
//	app_storage_pause       the run stops at its next barrier
//	app_storage_resume      the run goes on
//
// Each act is the admitted device's person's, confirmed in the page. The page names a store by its holder's id among the
// choices the list gave, and "hosted" for the plan's.

package main

import (
	"context"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

const pageStorageMovesPartName = "storage_moves"

// Each request's fields beside id and op.
var pageStorageMoveFields = map[string][]string{
	"app_storage_migrations": nil,
	"app_storage_migrate":    {"migration", "destination", "confirmed"},
	"app_storage_answer":     {"migration", "clash", "choice", "confirmed"},
	"app_storage_pause":      {"migration", "confirmed"},
	"app_storage_resume":     {"migration", "confirmed"},
}

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:  pageStorageMovesPartName,
		start: startPageStorageMoves,
		operations: func(op string) bool {
			_, ok := pageStorageMoveFields[op]
			return ok
		},
	})
}

// The core's jobs over this network's Sidecar.
type pageStorageMover interface {
	List(ctx context.Context) (*sidecar.StorageMigrationJobList, error)
	Migrate(ctx context.Context, params *sidecar.StorageMigrateParams, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error)
	Pause(ctx context.Context, migrationId sidecar.Id, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error)
	Resume(ctx context.Context, migrationId sidecar.Id, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error)
}

// See pageStorageMover.
type pageStorageJobs struct {
	jobs  *sidecar.StorageMigrationJobs
	local *sidecar.Sidecar
}

func (self *pageStorageJobs) List(ctx context.Context) (*sidecar.StorageMigrationJobList, error) {
	return self.jobs.List(ctx, self.local)
}

func (self *pageStorageJobs) Migrate(ctx context.Context, params *sidecar.StorageMigrateParams, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	return self.jobs.Migrate(ctx, self.local, params, origin)
}

func (self *pageStorageJobs) Pause(ctx context.Context, migrationId sidecar.Id, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	return self.jobs.Pause(ctx, self.local, migrationId, origin)
}

func (self *pageStorageJobs) Resume(ctx context.Context, migrationId sidecar.Id, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	return self.jobs.Resume(ctx, self.local, migrationId, origin)
}

// One network's moves. Safe for concurrent use.
type pageStorageMoves struct {
	mover pageStorageMover
	// the member whose device this browser is, admitted; with write, with full rights
	member func(write bool) (sidecar.Id, error)
	// ends every job and waits for them, before the store closes
	end func()
}

func startPageStorageMoves(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.ctx == nil || network.local == nil || network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(network.ctx)
	jobs := sidecar.NewStorageMigrationJobs(ctx, nil)
	return &pageStorageMoves{
		mover: &pageStorageJobs{jobs: jobs, local: network.local}, member: network.viewMember,
		end: func() {
			cancel()
			jobs.WaitJobs()
		},
	}, nil
}

// Stops each run as a closed tab would: the next page goes on from its record.
func (self *pageStorageMoves) Close() { self.end() }

// See the file header.
func (self *pageStorageMoves) HandleJson(ctx context.Context, raw []byte) []byte {
	args, ok := parsePageFields(raw, pageStorageMoveFields)
	if !ok {
		return pageStorageReply(args["id"], sidecarworker.CodeInvalid, nil)
	}
	list := args["op"] == "app_storage_migrations"
	if member, err := self.member(!list); err != nil || member == (sidecar.Id{}) {
		return pageStorageReply(args["id"], sidecarworker.CodeUnavailable, nil)
	}
	if list {
		moves, err := self.mover.List(ctx)
		if err != nil {
			return pageStorageReply(args["id"], pageStorageMoveCode(err), nil)
		}
		return pageStorageReply(args["id"], "", pageStorageMovesOf(moves))
	}
	state, err := self.act(ctx, args)
	if err != nil {
		return pageStorageReply(args["id"], pageStorageMoveCode(err), nil)
	}
	return pageStorageReply(args["id"], "", pageStorageMoveOf(state))
}

// One of the person's acts.
func (self *pageStorageMoves) act(ctx context.Context, args map[string]string) (*sidecar.StorageMigrationJobState, error) {
	migrationId, err := sidecar.ParseId(args["migration"])
	if args["confirmed"] != "yes" || err != nil {
		return nil, sidecar.ErrStorageMigrateParams
	}
	switch args["op"] {
	case "app_storage_migrate":
		return self.mover.Migrate(ctx, &sidecar.StorageMigrateParams{MigrationId: &migrationId, Destination: args["destination"]}, sidecar.SidecarActConfirmed)
	case "app_storage_pause":
		return self.mover.Pause(ctx, migrationId, sidecar.SidecarActConfirmed)
	case "app_storage_resume":
		return self.mover.Resume(ctx, migrationId, sidecar.SidecarActConfirmed)
	}
	clashId, err := sidecar.ParseId(args["clash"])
	if err != nil || args["choice"] == "" {
		return nil, sidecar.ErrStorageMigrateParams
	}
	return self.mover.Migrate(ctx, &sidecar.StorageMigrateParams{
		MigrationId: &migrationId, ClashId: &clashId, Choice: sidecar.SidecarMigrationResolution(args["choice"]),
	}, sidecar.SidecarActConfirmed)
}

// What the page is told of err.
func pageStorageMoveCode(err error) string {
	switch {
	case sidecar.EvsForkFound(err):
		// whatever ended the act beside it, the other store out of reach among them
		return sidecarworker.CodeUnverified
	case errors.Is(err, sidecar.ErrStorageMigrateParams):
		return sidecarworker.CodeInvalid
	case errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, sidecar.ErrStorageStoreUnreachable):
		return sidecarworker.CodeUnavailable
	}
	return pageStorageCode(err)
}

// The moves as the page shows them.
type pageStorageMovesView struct {
	Migrations []*pageStorageMoveView `json:"migrations"`
	// the store's holder did not answer, so its moves are missing
	HolderAway bool `json:"holder_away,omitempty"`
}

type pageStorageMoveView struct {
	Migration string `json:"migration"`
	State     string `json:"state"`
	Running   bool   `json:"running,omitempty"`
	// where it moves from and to: hosted, network or island, and the device's name
	Source      pageStoragePlaceView   `json:"source"`
	Destination *pageStoragePlaceView  `json:"destination,omitempty"`
	Choices     []pageStoragePlaceView `json:"choices"`
	Repos       int                    `json:"repos"`
	Moved       int                    `json:"moved"`
	Bytes       int64                  `json:"bytes"`
	// the destination's room, -1 where it is not known
	Room int64 `json:"room"`
	// the person reads what moves and starts it again
	Review  bool                    `json:"review,omitempty"`
	Clashes []*pageStorageClashView `json:"clashes"`
	// its last run ended with an error, and Move or Continue tries again
	Failed bool `json:"failed,omitempty"`
}

type pageStoragePlaceView struct {
	// what app_storage_migrate's destination names: a holder's id, or "hosted"
	Store string `json:"store,omitempty"`
	Mode  string `json:"mode"`
	Name  string `json:"name,omitempty"`
}

// One repo that waits for the person.
type pageStorageClashView struct {
	Clash   string   `json:"clash"`
	Name    string   `json:"name,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Reason  string   `json:"reason"`
	Choices []string `json:"choices"`
	// what keep both names the copy that moves
	KeepBothName string `json:"keep_both_name,omitempty"`
	// a settings merge that a person who writes the network's settings reviews on a device's app or terminal
	Settings bool `json:"settings,omitempty"`
}

func pageStorageMovesOf(list *sidecar.StorageMigrationJobList) *pageStorageMovesView {
	view := &pageStorageMovesView{Migrations: []*pageStorageMoveView{}}
	if list == nil {
		return view
	}
	view.HolderAway = list.HolderError != ""
	for _, state := range list.Migrations {
		if move := pageStorageMoveOf(state); move != nil {
			view.Migrations = append(view.Migrations, move)
		}
	}
	return view
}

func pageStoragePlaceOf(ref sidecar.StorageStoreRef) pageStoragePlaceView {
	place := pageStoragePlaceView{Mode: string(ref.Mode), Name: ref.Name}
	switch {
	case ref.Mode == sidecar.StorageModeHosted:
		place.Store = sidecar.StorageDestinationHosted
	case ref.HolderId != nil:
		place.Store = ref.HolderId.String()
	}
	return place
}

func pageStorageMoveOf(state *sidecar.StorageMigrationJobState) *pageStorageMoveView {
	if state == nil || state.Migration == nil {
		return nil
	}
	record := state.Migration
	view := &pageStorageMoveView{
		Migration: record.MigrationId.String(), State: string(record.State), Running: state.Running, Source: pageStoragePlaceOf(record.Source),
		Choices: []pageStoragePlaceView{}, Bytes: record.ByteCount, Room: record.RoomByteCount, Review: record.NeedsReview && !record.Reviewed,
		Clashes: []*pageStorageClashView{},
	}
	if record.Destination != nil {
		destination := pageStoragePlaceOf(*record.Destination)
		view.Destination = &destination
	}
	for _, ref := range record.Destinations {
		if place := pageStoragePlaceOf(ref); place.Store != "" && !slices.Contains(view.Choices, place) {
			view.Choices = append(view.Choices, place)
		}
	}
	for _, repo := range record.Repos {
		if repo == nil {
			continue
		}
		view.Repos += 1
		if repo.Finished() {
			view.Moved += 1
		}
	}
	for _, clash := range record.Clashes {
		if clash == nil || !clash.Open() {
			continue
		}
		row := &pageStorageClashView{Clash: clash.RepoId.String(), Name: clash.Name, Reason: clash.Reason, Choices: []string{}, KeepBothName: clash.KeepBothName}
		if clash.Kind != 0 {
			row.Kind = clash.Kind.String()
		}
		switch {
		case clash.ClashId == nil:
			// one a repo's run raised, which its repo names
			for _, choice := range clash.Answers() {
				row.Choices = append(row.Choices, string(choice))
			}
		case clash.Choice != "" && clash.Review:
			row.Clash, row.Settings = clash.ClashId.String(), true
		default:
			row.Clash = clash.ClashId.String()
			for _, choice := range clash.Choices {
				row.Choices = append(row.Choices, string(choice))
			}
		}
		view.Clashes = append(view.Clashes, row)
	}
	view.Failed = !state.Running && (state.JobError != "" || record.Error != "")
	return view
}
