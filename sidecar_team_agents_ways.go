//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_team_agents_ways.go -- how a teammate's tasks are worked on in a
// session of another maker's harness, and what bounds them. The person picks
// one before the Team sees the session, and by showing it agrees to it. A
// session of our own harness has no choice: it works on its tasks itself, up to
// the amount in dollars that the person said yes to.
//
//   - Nothing a teammate asks for runs in the session itself or in its folder.
//     Either way goes on with a copy of both.
//   - What holds is said before the session is shared and again before a request
//     is approved. Where that would change, no task runs before the person
//     agreed anew.

// How the tasks are worked on (SidecarTeamAgentWay.Id).
const (
	// our own harness goes on with a copy of the session, on a model paid by use
	SidecarAgentWayCopy = "copy"
	// the session's own harness does, with none of its own tools and with the
	// person's sign-in there
	SidecarAgentWayProgram = "program"
)

// What bounds the tasks of one access (a BoundId).
const (
	// an amount in dollars, counted on this device
	SidecarAgentBoundSpend = "spend"
	// an amount in dollars as the session's own harness counts it, and so many
	// tasks of so many minutes
	SidecarAgentBoundProgram = "program"
	// so many tasks of so many minutes: what they cost isn't measured
	SidecarAgentBoundTime = "time"
)

// Why a session did nothing more for the person, beside SidecarAgentHeldLimit
// and the others (SidecarTeamAgentUse.HeldId).
const (
	// every task of the access was used
	SidecarAgentHeldTasks = "tasks"
	// the task took longer than it may, and was ended
	SidecarAgentHeldTime = "time"
	// its harness couldn't be started so that the limits hold: nothing was done
	SidecarAgentHeldProgram = "program"
	// whose session it is has to agree anew to how it is shared
	SidecarAgentHeldTerms = "terms"
)

// How the tasks are worked on, and what bounds them.
type SidecarTeamAgentWay struct {
	// a SidecarAgentWay* value; "" for a session of our own harness
	Id string `json:"id"`
	// a SidecarAgentBound* value
	BoundId string `json:"bound_id"`
	// at the program and time bounds: how many tasks one access has, and how many
	// minutes each may take; else 0
	TaskCount   int64 `json:"task_count"`
	TaskMinutes int64 `json:"task_minutes"`
	// the harness of the session, for the sentences that name it
	HarnessName string `json:"harness_name"`
}

type SidecarTeamAgentWayList struct {
	exportedList[*SidecarTeamAgentWay]
}

func NewSidecarTeamAgentWayList() *SidecarTeamAgentWayList {
	return &SidecarTeamAgentWayList{exportedList: *newExportedList[*SidecarTeamAgentWay]()}
}

// Picks how a teammate's tasks are worked on in the own session that is open:
// one of its Ways, while CanChooseWay. It counts once the session is shown.
func (self *SidecarTeamAgentsViewController) SetWay(wayId string) {
}
