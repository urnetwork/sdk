//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_daemon_readable_sign_in.go -- what else on this computer keeps the account's sign-in where other programs
// read it: an old URnetwork app, or the URnetwork extension in a browser (sidecar's DESIGN.md §5.6, "Readable
// credentials"). Setting the computer up is refused beside one. One that comes later is an alarm of ur's daemon, and
// this is that alarm in the app, for a person who never reads `ur status` or `ur doctor`.
//
// A browser says nothing when its extension is updated, so while one is shown the daemon is asked again every
// ReadableSignInInterval, and at once at Retry, which the row's Check again presses.

import (
	"slices"
)

// SidecarDaemonReadableSignIn.KindId.
const (
	// a URnetwork app of an earlier version
	SidecarDaemonReadableSignInApp = "app"
	// the URnetwork browser extension
	SidecarDaemonReadableSignInExtension = "extension"
)

// One of them. Immutable.
type SidecarDaemonReadableSignIn struct {
	KindId string `json:"kind_id"`
	// An extension's browser as a person knows it ("Microsoft Edge"), and the extension's version there; "" where it
	// isn't known, and for an app.
	Browser        string `json:"browser"`
	BrowserVersion string `json:"browser_version"`
	// The first version of the extension that keeps no such sign-in, "" while none is out.
	CleanVersion string `json:"clean_version"`
	// The extension is turned off, so its update never erased the sign-in: the person turns it on, or removes it.
	Off bool `json:"off"`
}

type SidecarDaemonReadableSignInList struct {
	exportedList[*SidecarDaemonReadableSignIn]
}

func NewSidecarDaemonReadableSignInList() *SidecarDaemonReadableSignInList {
	return &SidecarDaemonReadableSignInList{exportedList: *newExportedList[*SidecarDaemonReadableSignIn]()}
}

// The rows as the page shows them, each once: two profiles of one browser are one row. A kind this build doesn't know
// has no sentence, and none is made up.
func sidecarDaemonReadableSignInsOf(stores []sidecarControlCredentialStore) *SidecarDaemonReadableSignInList {
	signIns := NewSidecarDaemonReadableSignInList()
	for _, store := range stores {
		if store.Kind != SidecarDaemonReadableSignInApp && store.Kind != SidecarDaemonReadableSignInExtension {
			continue
		}
		signIn := &SidecarDaemonReadableSignIn{
			KindId: store.Kind, Browser: sidecarPlainText(store.Browser), BrowserVersion: sidecarPlainText(store.Version),
			CleanVersion: sidecarPlainText(store.CleanVersion), Off: store.Off,
		}
		if !slices.ContainsFunc(signIns.getAll(), func(other *SidecarDaemonReadableSignIn) bool { return *other == *signIn }) {
			signIns.Add(signIn)
		}
	}
	return signIns
}

// The list to show now: the one that is shown, while it says the same, so a look that found nothing new changes nothing.
func (self *SidecarDaemonSnapshot) showReadableSignIns(signIns *SidecarDaemonReadableSignInList) {
	equal := func(a *SidecarDaemonReadableSignIn, b *SidecarDaemonReadableSignIn) bool { return *a == *b }
	if self.ReadableSignIns == nil || !slices.EqualFunc(self.ReadableSignIns.getAll(), signIns.getAll(), equal) {
		self.ReadableSignIns = signIns
	}
}
