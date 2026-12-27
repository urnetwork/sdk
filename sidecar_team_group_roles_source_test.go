//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, and the names of their params, as an app that follows ur sends them.
func TestSidecarTeamRemoteDirectoryMethodsMatchUr(t *testing.T) {
	for own, name := range map[string]string{
		sidecarControlMethodTeamDirectory:             sidecar.DaemonMethodTeamDirectory,
		sidecarControlMethodTeamDirectoryFollowPlan:   sidecar.DaemonMethodTeamDirectoryFollowPlan,
		sidecarControlMethodTeamDirectoryFollowBegin:  sidecar.DaemonMethodTeamDirectoryFollowBegin,
		sidecarControlMethodTeamDirectoryFollowFinish: sidecar.DaemonMethodTeamDirectoryFollowFinish,
	} {
		if own != name {
			t.Errorf("the daemon has %q for %q", name, own)
		}
	}
}

// A follow from the plan to the signature over a daemon: the person's key signs the bytes that the daemon built, for the
// role, the group and the plan that they confirmed.
func TestSidecarTeamRemoteFollow(t *testing.T) {
	signer := newTestPresenceSigner(t)
	actId, countersigned := sidecar.Id{9}, []byte("the act's countersigned bytes, as the daemon built them")
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodTeamDirectory: &sidecar.DirectoryRoles{Connected: true, SyncOn: true, MayChange: true, Roles: []*sidecar.DirectoryRole{
			{Key: "built_in:it_admin", Kind: "built_in", Name: "it_admin", Group: testTeamGroupKey},
		}, Groups: []*sidecar.DirectoryRoleGroup{{Group: testTeamGroupKey, Name: "Sales", RoleKey: "built_in:it_admin", Left: []*sidecar.DirectoryGroupPerson{{MemberId: sidecar.Id{4}, Email: "dee@team-test.example"}}}}},
		sidecarControlMethodTeamDirectoryFollowPlan:   &sidecar.SidecarFollowPlan{Digest: "the plan", Needed: 2},
		sidecarControlMethodTeamDirectoryFollowBegin:  map[string]any{"act_id": actId, "countersigned": countersigned},
		sidecarControlMethodTeamDirectoryFollowFinish: &sidecar.DaemonTeamRoleReply{ProposalId: "cd", Position: 12},
	}}
	actor := (&sidecarTeamRemoteCore{remote: daemon, presenceSigner: signer}).directoryActor()
	read, err := actor.DirectoryRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if groups := sidecarTeamGroupsReadOf(read); !groups.connected || !groups.mayChange || len(groups.groups) != 1 || groups.groups[0].roleKey != "built_in:it_admin" ||
		len(groups.roles) != 1 || groups.roles[0].kind != SidecarTeamAccessBuiltIn {
		t.Errorf("read %+v", groups)
	}
	if len(read.Groups[0].Left) != 1 || read.Groups[0].Left[0].Email != "dee@team-test.example" {
		t.Errorf("who left didn't cross: %+v", read.Groups[0])
	}
	step := &sidecar.DirectoryRolesStep{RoleKey: "built_in:it_admin", Group: testTeamGroupKey}
	plan, err := actor.PlanDirectoryFollow(t.Context(), step)
	if err != nil || plan.Digest != "the plan" || plan.Needed != 2 {
		t.Fatalf("the plan %+v, %v", plan, err)
	}
	before := len(daemon.taken())
	signed, err := actor.SignDirectoryFollow(t.Context(), step, plan.Digest)
	if err != nil || !signed.Waits || signed.Pending {
		t.Fatalf("signed %+v, %v", signed, err)
	}
	calls := daemon.taken()[before:]
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	begun, finished := &sidecar.DaemonTeamFollowParams{}, &sidecar.DaemonPresenceFinishParams{}
	testTeamRoleDecode(t, calls[0], sidecar.DaemonMethodTeamDirectoryFollowBegin, true, begun)
	testTeamRoleDecode(t, calls[1], sidecar.DaemonMethodTeamDirectoryFollowFinish, true, finished)
	if begun.RoleKey != "built_in:it_admin" || begun.Group != testTeamGroupKey || begun.Digest != "the plan" || finished.ActId != actId || !signer.verifies(finished.Evidence, countersigned) {
		t.Errorf("begun with %+v, finished with %+v", begun, finished)
	}
}
