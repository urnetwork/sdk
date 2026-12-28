//go:build !ios_extension

package sdk

// sidecar_team_checking.go -- how far this device is with the check of its
// network's log (DESIGN.md §7.9, owner decision 1174). A new device takes no
// server's word for the roles and devices of its network: it checks the log
// from its first entry on, and holds nothing of it until that is through. In a
// large Team this takes seconds to minutes, so the Team page says it.

// The check that runs now.
type SidecarTeamChecking struct {
	// how many of the log's entries are checked, and how many there are
	DoneCount  int64 `json:"done_count"`
	TotalCount int64 `json:"total_count"`
}
