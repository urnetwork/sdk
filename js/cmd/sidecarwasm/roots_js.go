//go:build js && wasm && sidecar_page

// The public authorities the page Worker trusts. Its connections that leave over the network's own path (web fetch, a
// linked calendar, a connected service, a plan's provider, another domain's MTA-STS policy for a mail sender, each over C4)
// are its own TLS sessions, which no browser checks for it, and Go finds no roots under js. Without these every one of them
// ends in an unknown authority. This file alone sets them: a program that sets them twice stops as it starts, and the page
// a case opens has the case's own in this file's place.

package main

import (
	_ "golang.org/x/crypto/x509roots/fallback"
)
