//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// ur.io's account pages load no core and read our servers' answer about a move by
// themselves: for every answer they show what the core shows.
func TestAccountStorageMovesReadAsTheCore(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	heard := []time.Duration{0, 5 * time.Minute, 5*time.Minute + time.Millisecond}
	moves := []*sidecar.StorageServedMove{nil}
	for _, state := range []string{"account", "unpaid", "moving", "paused", "failed", "done", "", "new"} {
		for _, waitsFor := range []sidecar.StorageMoveWait{
			sidecar.StorageMoveWaitNone, sidecar.StorageMoveWaitDevice, sidecar.StorageMoveWaitConnection, sidecar.StorageMoveWaitUnmetered, "new",
		} {
			for _, ago := range heard {
				for _, lost := range []bool{false, true} {
					moves = append(moves, &sidecar.StorageServedMove{
						StorageMoveReport: sidecar.StorageMoveReport{
							MigrationId: sidecar.NewId(), State: state, WaitsFor: waitsFor,
							Home: len(moves)%4 == 1, RepoCount: 5, MovedRepoCount: 2, ByteCount: 900, MovedByteCount: 300,
						},
						ClientId: sidecar.NewId(), DeviceName: fmt.Sprintf("device %d", len(moves)), Phone: len(moves)%2 == 0,
						HeardAtMs: now.Add(-ago).UnixMilli(), Lost: lost, LostChanges: lost && len(moves)%3 == 0,
					})
				}
			}
		}
	}
	compare := func(name string, served *sidecar.StorageServedMoves) {
		t.Helper()
		body, err := json.Marshal(served)
		if err != nil {
			t.Fatal(err)
		}
		account := &accountStorageMoves{}
		if err := json.Unmarshal(body, account); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if account.Log != served.Log || account.LogDeviceName != served.LogDeviceName || account.Files != served.Files || account.NeedNanoUsd != served.NeedNanoUsd {
			t.Errorf("%s: read %+v of %+v", name, account, served)
		}
		coreShown, shown := served.Shown(), account.Shown()
		if (coreShown == nil) != (shown == nil) {
			t.Fatalf("%s: shows %v, the core %v", name, shown, coreShown)
		}
		if coreShown != nil {
			want := &accountStorageMove{
				MigrationId: connect.Id(coreShown.MigrationId), State: coreShown.State, WaitsFor: string(coreShown.WaitsFor), Home: coreShown.Home,
				RepoCount: coreShown.RepoCount, MovedRepoCount: coreShown.MovedRepoCount,
				ByteCount: coreShown.ByteCount, MovedByteCount: coreShown.MovedByteCount,
				ClientId: connect.Id(coreShown.ClientId), DeviceName: coreShown.DeviceName, Phone: coreShown.Phone,
				HeardAtMs: coreShown.HeardAtMs, Lost: coreShown.Lost, LostChanges: coreShown.LostChanges,
			}
			if *shown != *want {
				t.Errorf("%s: shows %+v, the core %+v", name, shown, want)
			}
			coreState, coreStep, coreWait := coreShown.Shown(now, served.Files)
			state, step, wait := shown.Shown(now, account.Files)
			if state != string(coreState) || step != coreStep || wait != string(coreWait) {
				t.Errorf("%s: %q %q %q, the core %q %q %q", name, state, step, wait, coreState, coreStep, coreWait)
			}
		}
		wantDevices := []*accountStorageMoveDevice{}
		for _, device := range served.Devices(now) {
			wantDevices = append(wantDevices, &accountStorageMoveDevice{
				ClientId: connect.Id(device.ClientId), Name: device.Name, This: device.This, Phone: device.Phone,
				State: device.State, WaitsFor: string(device.WaitsFor),
				ByteCount: device.ByteCount, MovedByteCount: device.MovedByteCount, HeardAtMs: device.HeardAtMs,
				LetIn: device.LetIn, PairedMillis: device.PairedMillis,
			})
		}
		if devices := account.Devices(now); !reflect.DeepEqual(devices, wantDevices) {
			t.Errorf("%s: other devices than the core's", name)
		}
	}
	compare("no move", &sidecar.StorageServedMoves{Log: sidecar.StorageServedLogDevices, LogDeviceName: "phone", Files: sidecar.StorageServedFilesGo})
	for _, files := range []string{sidecar.StorageServedFilesUnpaid, sidecar.StorageServedFilesCredit, sidecar.StorageServedFilesGo, ""} {
		for index, move := range moves {
			name := fmt.Sprintf("files %q, move %d", files, index)
			compare(name, &sidecar.StorageServedMoves{Moves: []*sidecar.StorageServedMove{move}, Log: sidecar.StorageServedLogHosted, Files: files, NeedNanoUsd: 7})
			// which of two is shown
			other := moves[(index*37+11)%len(moves)]
			compare(name+" and another", &sidecar.StorageServedMoves{Moves: []*sidecar.StorageServedMove{move, other}, Files: files})
		}
	}
	if accountStorageLogDevices != sidecar.StorageServedLogDevices {
		t.Errorf("the log on a device is %q, the core's %q", accountStorageLogDevices, sidecar.StorageServedLogDevices)
	}
}
