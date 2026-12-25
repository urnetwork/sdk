//go:build !ios_extension

package sdk

// Whether something is kept (SidecarLeftOpenSnapshot.KeptId, NetworkMenuSnapshot.KeptId). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// not known yet, or there is no Bot here: say nothing of it
	SidecarLeftOpenKeptUnknown = ""
	SidecarLeftOpenKeptNone    = "none"
	// there is unsaved work here, in KeptCount folders
	SidecarLeftOpenKeptWork = "kept"
	// it can't be read, so say that and never that nothing is there
	SidecarLeftOpenKeptUnread = "unread"
)
