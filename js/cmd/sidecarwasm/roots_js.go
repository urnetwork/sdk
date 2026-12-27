//go:build js && wasm && sidecar_page

// The public authorities the page Worker trusts. Its connections that leave over the network's own path (web fetch, a
// linked calendar, a connected service, a plan's provider, each over C4) are its own TLS sessions, which no browser checks
// for it, and Go finds no roots under js. Without these every one of them ends in an unknown authority.

package main

import (
	_ "golang.org/x/crypto/x509roots/fallback"
)
