//go:build js && wasm && sidecar_page

// The setup of machines in the person's own cloud (sidecar's cloud_program.go; owner decision 1427). The clouds' adapters
// are a program of their own in this Worker (cmd/sidecarcloudwasm), which worker.js loads for the first act that asks a
// cloud. This one keeps the machines' records, makes the connections and has the keys (keystore_cloud_js.go).
//
// A person signs in to their cloud in another tab, which the cloud sends back to the key origin's cloud-return.html. That
// page finds this Worker by the sign-in's own key and hands it the answer (worker.js's waitForCloudReturn).

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/js/pageworker"
)

const (
	// The clouds' program as worker.js knows it, and worker.js's function that waits for a sign-in's answer.
	pageCloudProgramName        = "cloud"
	pageCloudReturnFunctionName = "urnetworkSidecarCloudReturn"
)

var errPageCloudProgram = errors.New("the setup of your own cloud couldn't be loaded")

// Gives a person's Sidecar the clouds' program, with the device's keys for the machines in database. The cloud settings
// become a copy.
func applyPageCloud(settings *sidecar.SidecarSettings, database *indexedDb) {
	cloudSettings := sidecar.DefaultCloudSettings()
	if settings.Cloud != nil {
		copied := *settings.Cloud
		cloudSettings = &copied
	}
	keys := newPageCloudKeys(database)
	cloudSettings.Host = pageCloudProgram().Host(func(*sidecar.Sidecar) (sidecar.CloudSigningKeyStore, error) {
		return keys, nil
	})
	settings.Cloud = cloudSettings
}

// The clouds' program, as every network of this Worker reaches it. It starts with the first act.
var pageCloudProgram = sync.OnceValue(func() *sidecar.CloudProgramPage {
	link := pageworker.NewLink(pageworker.CloudFunctionName)
	program := sidecar.NewCloudProgramPage(func(ctx context.Context) (net.Conn, error) {
		word, err := pageSidePrograms.run(ctx, pageCloudProgramName)
		if err != nil {
			return nil, err
		}
		if word != "" {
			return nil, fmt.Errorf("%w: %s", errPageCloudProgram, word)
		}
		return link.Dial(ctx)
	})
	link.Serve(pageworker.PageCloudFunctionName, program.ServeConn)
	pageSidePrograms.whenEnded(pageCloudProgramName, func() {
		link.Ended()
		program.Ended()
	})
	return program
})

// See sdk.SidecarPageCloudReturn. Nil where this Worker has no way back.
func pageCloudReturn() sdk.SidecarPageCloudReturn {
	wait := js.Global().Get(pageCloudReturnFunctionName)
	if wait.Type() != js.TypeFunction {
		return nil
	}
	return func(key string, received func(address string)) func() {
		callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if 0 < len(args) && args[0].Type() == js.TypeString {
				received(args[0].String())
			}
			return nil
		})
		stop := wait.Invoke(key, callback)
		return sync.OnceFunc(func() {
			if stop.Type() == js.TypeFunction {
				stop.Invoke()
			}
			callback.Release()
		})
	}
}
