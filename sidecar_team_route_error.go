//go:build !ios_extension

package sdk

// sidecar_team_route_error.go -- what a Team's routes say in a 200 that did nothing, for the
// app that asks them itself (sidecar_team_actions.go) and for ur.io's page, whose Worker has
// the page ask them (sidecar_team_page_requests.go).

// The server's refusal of a member-remove for a member it does not hold, as server's model.ErrNetworkMemberNotFound
// and ur admin members remove name it: denied already, by an earlier removal or SCIM, so the signature is what is owed.
const sidecarTeamNoSuchMemberMessage = "No such member of the team."

// The error object a route's answer may carry: a code where the route names one, and its message.
type sidecarTeamRouteError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	// member-remove's alone, of a removal that waits
	CanSuspend        bool  `json:"can_suspend,omitempty"`
	UnsignedMemberIds []*Id `json:"unsigned_member_ids,omitempty"`
}

// What the server says of a device's statement on a person or on others' devices (server's model/network_member_act_model.go),
// by the ids that the apps have words for. Nothing was done but with statement_used, of which nobody knows.
var sidecarTeamStatementCodes = map[string]string{
	"statement_needed":   SidecarTeamErrorFailed,
	"statement_invalid":  SidecarTeamErrorFailed,
	"statement_other":    SidecarTeamErrorChanged,
	"statement_late":     SidecarTeamErrorChanged,
	"statement_device":   SidecarTeamNotHere,
	"statement_presence": SidecarTeamErrorPresence,
	"statement_right":    SidecarTeamErrorRole,
	"statement_used":     SidecarTeamErrorUnknown,
}

// The limit that a route's refusal names (sidecarTeamLimitOf).
type sidecarTeamLimit struct {
	key          string
	limit        int64
	retryAfterMs int64
	// a plan or credit would lift it
	upgrade bool
	// key is one that this build knows
	known bool
	// key, limit and the wait in English, "" where this build has no words for them
	sentence string
}
