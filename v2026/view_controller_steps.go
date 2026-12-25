//go:build !ios_extension && !js

package sdk

// What a view controller that works by itself runs on: one goroutine that takes its next
// step when something was asked for or the time has come, and one that tells its
// listeners. A step answers when the next one is due, so a test takes the steps itself,
// with its own clock.

import (
	"context"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A wait is never longer than this, since a timer can stand still while the machine
// sleeps.
const viewStepsWaitMax = 10 * time.Minute

// Steps until the context ends: again when the monitor is notified, and at the time the
// step answered, zero for only when notified.
func runViewSteps(ctx context.Context, monitor *connect.Monitor, now func() time.Time, step func() time.Time) {
	for ctx.Err() == nil {
		notify := monitor.NotifyChannel()
		next := step()
		wait := viewStepsWaitMax
		if !next.IsZero() {
			wait = min(max(next.Sub(now()), 0), wait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-notify:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// Delivers the newest snapshot until the context ends. take answers it, and its version,
// 0 for a state nobody changed yet. The changes made while one is delivered come as one.
func runViewPublish[S any](ctx context.Context, monitor *connect.Monitor, take func() (S, uint64), deliver func(snapshot S)) {
	var deliveredVersion uint64
	for ctx.Err() == nil {
		notify := monitor.NotifyChannel()
		if snapshot, version := take(); version != deliveredVersion {
			deliveredVersion = version
			deliver(snapshot)
			continue
		}
		select {
		case <-ctx.Done():
		case <-notify:
		}
	}
}

// Has the device close the view controller when it closes. setOnClose takes what the
// view controller calls when it closes first.
func closeWithDevice(device Device, vc ViewController, setOnClose func(onClose func())) {
	manager, ok := device.(interface {
		openViewController(vc ViewController)
		closeViewController(vc ViewController)
	})
	if !ok {
		return
	}
	setOnClose(func() { manager.closeViewController(vc) })
	manager.openViewController(vc)
}

// The app's local state directory, "" when it has none.
func networkSpaceLocalStorageDir(networkSpace *NetworkSpace) string {
	if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		return asyncLocalState.GetLocalState().localStorageDir
	}
	return ""
}

// The chain settings a device of this network space has.
func networkSpaceSnChainSettings(networkSpace *NetworkSpace) *SnChainSettings {
	return (&snDevice{networkSpace: networkSpace}).GetSnChainSettings()
}
