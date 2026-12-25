//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The core's jobs as a test scripts them.
type testMover struct {
	list *sidecar.StorageMigrationJobList
	acts []string
	err  error
}

func (self *testMover) did(act string, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	self.acts = append(self.acts, fmt.Sprintf("%s %t", act, origin == sidecar.SidecarActConfirmed))
	if self.err != nil {
		return nil, self.err
	}
	return self.list.Migrations[0], nil
}

func (self *testMover) List(ctx context.Context) (*sidecar.StorageMigrationJobList, error) {
	return self.list, self.err
}

func (self *testMover) Migrate(ctx context.Context, params *sidecar.StorageMigrateParams, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	if params.ClashId != nil {
		return self.did(fmt.Sprintf("answer %d %d %s", params.MigrationId[0], params.ClashId[0], params.Choice), origin)
	}
	return self.did(fmt.Sprintf("move %d into %q", params.MigrationId[0], params.Destination), origin)
}

func (self *testMover) Pause(ctx context.Context, migrationId sidecar.Id, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	return self.did(fmt.Sprintf("pause %d", migrationId[0]), origin)
}

func (self *testMover) Resume(ctx context.Context, migrationId sidecar.Id, origin sidecar.SidecarActOrigin) (*sidecar.StorageMigrationJobState, error) {
	return self.did(fmt.Sprintf("resume %d", migrationId[0]), origin)
}

// This browser's island waiting to move into the NAS's store or the plan's.
func testMove() *sidecar.StorageMigrationJobState {
	browser, nas, clash := sidecar.Id{1}, sidecar.Id{2}, sidecar.Id{7}
	return &sidecar.StorageMigrationJobState{Migration: &sidecar.SidecarMigration{
		MigrationId: sidecar.Id{9}, State: sidecar.SidecarMigrationClashed, Source: sidecar.StorageStoreRef{Mode: sidecar.StorageModeIsland, HolderId: &browser, Name: "browser"},
		Destinations: []sidecar.StorageStoreRef{{Mode: sidecar.StorageModeNetwork, HolderId: &nas, Name: "nas"}, {Mode: sidecar.StorageModeHosted}},
		Repos:        []*sidecar.SidecarMigrationRepo{{RepoId: sidecar.Id{3}}, {RepoId: sidecar.Id{4}}},
		Clashes: []*sidecar.SidecarMigrationClash{
			{ClashId: &clash, RepoId: sidecar.Id{3}, Reason: sidecar.SidecarMigrationClashName, Name: "notes",
				Choices: []sidecar.SidecarMigrationResolution{sidecar.SidecarMigrationKeepBoth, sidecar.SidecarMigrationSkip}, KeepBothName: "notes (browser)"},
			{RepoId: sidecar.Id{4}, Reason: sidecar.SidecarMigrationClashNoRoom},
			{ClashId: &clash, RepoId: sidecar.Id{5}, Choice: sidecar.SidecarMigrationSkip},
			{ClashId: &clash, RepoId: sidecar.Id{6}, Choice: sidecar.SidecarMigrationMerge, Review: true},
		},
		ByteCount: 4096, RoomByteCount: -1, NeedsReview: true,
	}}
}

// The moves this browser lists say what waits, and each act is the admitted device's person's own.
func TestStorageMovesAreListedAndThePersons(t *testing.T) {
	mover := &testMover{list: &sidecar.StorageMigrationJobList{Migrations: []*sidecar.StorageMigrationJobState{testMove()}, HolderError: "away"}}
	reads, writes, ended := true, true, 0
	moves := &pageStorageMoves{mover: mover, end: func() { ended += 1 }, member: func(write bool) (sidecar.Id, error) {
		if write && !writes || !reads {
			return sidecar.Id{}, errPageView
		}
		return sidecar.Id{8}, nil
	}}
	migration, clash, nas := sidecar.Id{9}, sidecar.Id{7}, sidecar.Id{2}
	call := func(fields string, wantCode string, wantAct string) json.RawMessage {
		t.Helper()
		mover.acts = nil
		reply := struct {
			Ok   bool            `json:"ok"`
			Code string          `json:"code"`
			View json.RawMessage `json:"view"`
		}{}
		if err := json.Unmarshal(moves.HandleJson(t.Context(), []byte(`{"id":"x",`+fields+`}`)), &reply); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(mover.acts, "; "); reply.Ok != (wantCode == "") || reply.Code != wantCode || got != wantAct {
			t.Errorf("%s: %+v, did %q", fields, reply, got)
		}
		return reply.View
	}
	view := &pageStorageMovesView{}
	if err := json.Unmarshal(call(`"op":"app_storage_migrations"`, "", ""), view); err != nil || len(view.Migrations) != 1 || !view.HolderAway {
		t.Fatalf("%+v %v", view, err)
	}
	move := view.Migrations[0]
	if move.State != "clash" || move.Source.Name != "browser" || len(move.Choices) != 2 || move.Choices[0].Store != nas.String() || move.Choices[1].Store != "hosted" ||
		move.Repos != 2 || move.Moved != 0 || move.Bytes != 4096 || move.Room != -1 || !move.Review || move.Failed {
		t.Errorf("the move reads %+v", move)
	}
	shown := []string{}
	for _, row := range move.Clashes {
		shown = append(shown, fmt.Sprintf("%s %s %v %t", row.Clash[:2], row.Reason, row.Choices, row.Settings))
	}
	if want := "07 name [keep-both skip] false; 04 no_room [retry skip] false; 07  [] true"; strings.Join(shown, "; ") != want {
		t.Errorf("the clashes read %q", shown)
	}

	named := `"migration":"` + migration.String() + `"`
	call(`"op":"app_storage_migrate",`+named+`,"destination":"`+nas.String()+`","confirmed":true`, "", `move 9 into "`+nas.String()+`" true`)
	call(`"op":"app_storage_answer",`+named+`,"clash":"`+clash.String()+`","choice":"keep-both","confirmed":true`, "", "answer 9 7 keep-both true")
	call(`"op":"app_storage_pause",`+named+`,"confirmed":true`, "", "pause 9 true")
	call(`"op":"app_storage_resume",`+named+`,"confirmed":true`, "", "resume 9 true")
	call(`"op":"app_storage_migrate",`+named, "invalid", "")
	call(`"op":"app_storage_migrate","migration":"nas","confirmed":true`, "invalid", "")
	call(`"op":"app_storage_answer",`+named+`,"clash":"`+clash.String()+`","confirmed":true`, "invalid", "")
	call(`"op":"app_storage_migrations","origin":"tool"`, "invalid", "")
	mover.err = sidecar.ErrStorageClashOpen
	call(`"op":"app_storage_migrate",`+named+`,"confirmed":true`, sidecar.StorageRefusalClashOpen, `move 9 into "" true`)
	mover.err = sidecar.ErrStorageStoreUnreachable
	call(`"op":"app_storage_migrations"`, "unavailable", "")
	// a store found with two histories is told as that, also where the other store is out of reach beside it
	mover.err = errors.Join(sidecar.ErrStorageStoreUnreachable, sidecar.ErrEvsHeadForked)
	call(`"op":"app_storage_migrate",`+named+`,"confirmed":true`, "unverified", `move 9 into "" true`)
	call(`"op":"app_storage_migrations"`, "unverified", "")
	mover.err = errors.New("an error of nobody's")
	call(`"op":"app_storage_pause",`+named+`,"confirmed":true`, "failed", "pause 9 true")

	// a member who may only read sees the moves and starts none, and a browser no device admitted sees none
	mover.err, writes = nil, false
	call(`"op":"app_storage_migrations"`, "", "")
	call(`"op":"app_storage_resume",`+named+`,"confirmed":true`, "unavailable", "")
	reads = false
	call(`"op":"app_storage_migrations"`, "unavailable", "")
	if moves.Close(); ended != 1 {
		t.Error("the jobs outlive the page")
	}
	for _, network := range []*pageNetwork{nil, {}, {local: &sidecar.Sidecar{}, ctx: t.Context()}, {ephemeral: true, local: &sidecar.Sidecar{}, memberDevice: true, ctx: t.Context()}} {
		if _, err := startPageStorageMoves(network); err == nil {
			t.Error("moves started on no member device")
		}
	}
}
