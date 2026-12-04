//go:build js && wasm && sidecar_page

// Installs the protected member page's write-only support log before constructing its Sidecar.

package main

import "github.com/urnetwork/sidecar"

// The local capture handle. Its dynamic type keeps the ring outside SupportClient's native bundle source.
type pageSupportLog = sidecar.MemberPageSupportLog

// Selects local capture for the protected member leg only. A verified PageApprovalChannel attaches its sealed store.
func newPageSupportLog(settings *sidecar.SidecarSettings, memberDevice bool) *pageSupportLog {
	if !memberDevice {
		return nil
	}
	log := sidecar.NewMemberPageSupportLog(settings.Support, settings.Clock)
	settings.SupportLog = log
	return log
}
