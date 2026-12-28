//go:build !ios_extension && sidecar_http

package sdk

// sidecar_team_view_http.go -- the Team screens' sources in a build that has no sidecar: none
// (sidecar_team_view_none.go).

// The person's sign-in is not the reason that nothing is shown, so the view
// asks after none.
func newSidecarViewPersonMember(owner *Sidecar, api *Api) sidecarViewMember {
	return nil
}

func newSidecarTeamViewSource(owner *Sidecar, api *Api) *sidecarTeamNoSource {
	return &sidecarTeamNoSource{}
}
