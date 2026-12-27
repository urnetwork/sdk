//go:build js && wasm && sidecar_page

// ur.io's program that sets up and manages machines in a person's own cloud (sidecar's cloud_program_serve.go; owner
// decision 1427): Google's and Amazon's interfaces, and the TLS to them. It runs in the page Worker beside the page's
// program (cmd/sidecarwasm), which has the records, the keys and the connections. worker.js starts it for the first act
// that asks a cloud (sidecar-cloud.wasm).
//
// It has no network of its own: the page's program connects it to the clouds' own addresses alone. It holds the person's
// sign-in for a setup, in memory, and never a key.
package main

import (
	"syscall/js"

	// a browser gives its page no certificate authorities to check a cloud's own by
	_ "golang.org/x/crypto/x509roots/fallback"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/pageworker"
)

func main() {
	link := pageworker.NewLink(pageworker.PageCloudFunctionName)
	program := sidecar.NewCloudProgram(&sidecar.CloudProgramArgs{Dial: link.Dial})
	link.Serve(pageworker.CloudFunctionName, program.ServeConn)
	js.Global().Call("urnetworkSidecarProgramReady", "cloud")
	select {}
}
