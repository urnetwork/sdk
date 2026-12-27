//go:build !ios_extension && !sidecar_http && js && sidecar_page

// A page in a browser has its own way to the compiler (sidecar_go_app_build_page.go): the site serves it.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type goAppToolchainDownload interface {
	Remove(ctx context.Context) error
}

func newGoAppDownloadBuilder(builder sidecar.GoAppBuilder, _ *goAppTools, _ goAppToolchainDownload, _ func()) sidecar.GoAppBuilder {
	return builder
}

func openGoAppToolchainDownload(*sidecar.Sidecar) goAppToolchainDownload {
	return nil
}
