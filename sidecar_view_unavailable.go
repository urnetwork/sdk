//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What a view's source answers in a build that has no core or daemon to ask.
var errSidecarViewUnavailable = &sidecarReadError{state: SidecarReadUnavailable}
