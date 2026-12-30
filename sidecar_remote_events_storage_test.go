//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Comparing two listeners alone would also pass if both dropped the same data.
// Check the actual status an app receives, including the conversion of deadlines.
func TestStorageEventCarriesTheDaemonSnapshot(t *testing.T) {
	event := testFullCoreEvent(t, sidecar.SidecarEventStorage, 7)
	state := event.Storage
	deletes := state.GraceEnd.Add(24 * time.Hour)
	state.CanMoveHome = true
	state.ApartRepos, state.ApartMoreCount = "taxes\nnotes", 119
	state.PlanEnd = &sidecar.QuotaPlanEnd{State: "kept", EndTime: state.GraceEnd, DeleteTime: &deletes, Chosen: true, ByteCount: 118}
	expected := &SidecarStorageStatus{
		Mode: "network", Holder: "store", HolderId: sidecarIdOf(state.HolderId), HolderThis: true,
		HolderEnclave: true, HolderProvider: "provider", HolderEndMillis: state.HolderEnd.UnixMilli(),
		HolderCloud: "gcp", HolderAccount: "project", GraceKind: "lapse", GraceReason: "payment_failed",
		GraceEndMillis: state.GraceEnd.UnixMilli(), GraceWarningMillis: state.GraceWarning.UnixMilli(),
		Clearable: true, Backup: true, BackupRecovery: true, StoreByteCount: 100,
		CapByteCount: 101, DiskByteCount: 102, DiskFreeByteCount: 103, Full: true,
		CacheByteCount: 104, CacheCapByteCount: 105, QueuedCount: 106, HolderReachable: true, HolderRestored: true, HolderUnasked: true,
		MigrationPending: true, MigrationByteCount: 107, MigrationCount: 108, Migration: "running",
		PairedCount: 109, PairingPending: true, LeftCount: 110,
		Switching: true, SwitchingWaits: true, FinishingWrites: true,
		HostedByteCount: 114, IncludedByteCount: 115, CanMoveToHosted: true, MoveVersion: 116,
		CanMoveHome: true, PlanEndId: "kept", PlanEndChosen: true, PlanEndedAtMillis: state.GraceEnd.UnixMilli(),
		PlanEndDeletesAtMillis: deletes.UnixMilli(), PlanEndByteCount: 118,
		Apart: "keeps_own", ApartRepos: "taxes\nnotes", ApartMoreCount: 119, ConflictCount: 117,
		Restored: "words", RestoredExportMillis: state.RestoredExport.UnixMilli(),
		RefusedCount: 113, RefusedRepo: "letters", RefusedPath: "report.md", RefusedCode: "REPO_DELETED",
		MovingRepo: "notes", MovingWait: "disk_full", NotOpen: "disk_full",
		ImportExportMillis: state.ImportExport.UnixMilli(), ImportKeptCount: 111, ImportUnkeptCount: 112,
	}
	wire, err := json.Marshal(&sidecar.DaemonEvent{
		Kind: "storage", Generation: 7, Storage: sidecar.NewDaemonStorageState(state),
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &sidecarControlEvent{}
	if err := json.Unmarshal(wire, remote); err != nil {
		t.Fatal(err)
	}
	core := sidecarCoreEventOf(remote)
	local := newSidecarEventOf(&event)
	js := remote.boundEvent()
	if remote.Storage == nil || remote.Storage.HolderId == nil {
		t.Fatal("the daemon's holder is absent on the event wire")
	}
	// A later update of either input must not change the listener's copy.
	*state.HolderId = sidecar.NewId()
	*remote.Storage.HolderId = *NewId()
	for path, bound := range map[string]*SidecarEvent{"local": local, "remote": newSidecarEventOf(&core), "js": js} {
		if bound.Kind != "storage" || bound.Generation != 7 || !reflect.DeepEqual(bound.Storage, expected) {
			t.Errorf("%s listener received a different storage snapshot: %+v", path, bound.Storage)
		}
	}
}

func TestStorageEventPreservesAbsentValues(t *testing.T) {
	wire := &sidecarControlEvent{}
	if err := json.Unmarshal([]byte(`{"kind":"storage","generation":1,"storage":{"mode":"hosted","queued":2,"auth_key":"private","migrations":1}}`), wire); err != nil {
		t.Fatal(err)
	}
	core := sidecarCoreEventOf(wire)
	if core.Storage == nil || !core.Storage.HolderEnd.IsZero() || !core.Storage.GraceEnd.IsZero() || !core.Storage.GraceWarning.IsZero() {
		t.Fatal("an absent storage deadline changed")
	}
	// A write queue or a migration with no inventory is not a migration byte total.
	expected := &SidecarStorageStatus{Mode: "hosted", QueuedCount: 2, MigrationCount: 1}
	for _, bound := range []*SidecarEvent{wire.boundEvent(), newSidecarEventOf(&core)} {
		if !reflect.DeepEqual(bound.Storage, expected) || strings.Contains(testBoundEventJson(t, bound), "private") {
			t.Errorf("unexpected hosted status: %+v", bound.Storage)
		}
	}
	wire.Storage = nil
	core = sidecarCoreEventOf(wire)
	if core.Storage != nil || wire.boundEvent().Storage != nil || newSidecarEventOf(&core).Storage != nil {
		t.Error("an absent storage object appeared on an older daemon's event")
	}
	maxInt := int(^uint(0) >> 1)
	large := (&sidecarControlEventStorage{Queued: maxInt, Migrations: maxInt, Paired: maxInt}).boundStatus()
	if large.QueuedCount != math.MaxInt32 || large.MigrationCount != math.MaxInt32 || large.PairedCount != math.MaxInt32 {
		t.Error("a large count wrapped in the binding")
	}
}

// Every field of the daemon's storage event reaches the listener as the status read answers it, one added later too: a
// field sidecarCoreEventOf leaves out would undo at the next event what the read just showed, as an imported store's
// wait for the 12 words.
func TestStorageEventKeepsEveryFieldOfTheStatusRead(t *testing.T) {
	storage := &sidecarControlEventStorage{}
	value := reflect.ValueOf(storage).Elem()
	for i := range value.NumField() {
		field := value.Field(i)
		switch field.Kind() {
		case reflect.String:
			field.SetString("synthetic-" + value.Type().Field(i).Name)
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int, reflect.Int64:
			field.SetInt(int64(1000 + i))
		case reflect.Pointer:
			if field.Type() == reflect.TypeFor[*Id]() {
				field.Set(reflect.ValueOf(NewId()))
				break
			}
			field.Set(reflect.New(field.Type().Elem()))
			testSetEveryDaemonField(t, field.Elem())
		default:
			t.Fatalf("%s is a %s, which this test does not fill", value.Type().Field(i).Name, field.Kind())
		}
	}
	core := sidecarCoreEventOf(&sidecarControlEvent{Kind: "storage", Generation: 1, Storage: storage})
	heard, read := reflect.ValueOf(newSidecarEventOf(&core).Storage).Elem(), reflect.ValueOf(storage.boundStatus()).Elem()
	if status := storage.boundStatus(); status.PlanEndId == "" || status.PlanEndedAtMillis == 0 || status.PlanEndDeletesAtMillis == 0 {
		t.Fatalf("CONTROL FAILED: the read has no plan's end: %+v", status)
	}
	for i := range read.NumField() {
		if !reflect.DeepEqual(heard.Field(i).Interface(), read.Field(i).Interface()) {
			t.Errorf("%s: the event says %v, the read %v", read.Type().Field(i).Name, heard.Field(i).Interface(), read.Field(i).Interface())
		}
	}
}
