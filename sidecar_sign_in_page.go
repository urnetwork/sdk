//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The page of a sign-in that runs, where the person's own browser has it: a
// service's (SidecarConnectionsSnapshot.SignInPageId) or a plan's
// (SidecarPersonalPlanStep.SignInPageId). Nobody can tell that a browser window was
// closed, so a page says that it waits, and opens the same sign-in's page again.
const (
	// there is none to open again
	SidecarSignInPageNone   = ""
	SidecarSignInPageOpened = "opened"
	// the app could not open it: opening it again tries once more
	SidecarSignInPageNotOpened = "not_opened"
)

func sidecarSignInPageOf(opened bool) string {
	if opened {
		return SidecarSignInPageOpened
	}
	return SidecarSignInPageNotOpened
}
