//go:build sidecar_alone

package alone

// team_groups_test.go -- roles from the groups of the company's provider (DESIGN-UI.md, TM8): the directory's side of a group, and
// the page "Groups and roles", on which a person lets a role follow it and gives it by name.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// How long a device takes to look at the provider's groups and to take the role from who left (sidecar's
// DirectoryRolesSettings: a look every 10 minutes, and half a minute before it signs).
const groupRolesWithin = 15 * time.Minute

// The company makes a group in its directory, with members in it.
func (self *App) MakeGroupInDirectory(of companyDirectory, name string, members ...*App) (id string) {
	self.t.Helper()
	in := []any{}
	for _, member := range members {
		userId, _, status := self.directoryFinds(of, member.Address)
		if userId == "" {
			self.t.Fatalf("the directory doesn't find %s in the Team: %d", member.Address, status)
		}
		in = append(in, map[string]any{"value": userId})
	}
	status, said := self.askAsDirectory(of, http.MethodPost, "/Groups", map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:Group"}, "displayName": name, "members": in,
	}, nil)
	made := struct {
		Id string `json:"id"`
	}{}
	if status != http.StatusCreated || json.Unmarshal([]byte(said), &made) != nil || made.Id == "" {
		self.t.Fatalf("the directory makes no group: %d: %s", status, said)
	}
	return made.Id
}

// The company puts member into the group, or takes them out of it.
func (self *App) PutInGroup(of companyDirectory, group string, member *App, in bool) {
	self.t.Helper()
	userId, _, _ := self.directoryFinds(of, member.Address)
	change := map[string]any{"op": "remove", "path": `members[value eq "` + userId + `"]`}
	if in {
		change = map[string]any{"op": "add", "path": "members", "value": []any{map[string]any{"value": userId}}}
	}
	if status, said := self.askAsDirectory(of, http.MethodPatch, "/Groups/"+group, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"}, "Operations": []any{change},
	}, &map[string]any{}); status/100 != 2 {
		self.t.Fatalf("the directory doesn't change the group: %d: %s", status, said)
	}
}

// Shows what the change does, and makes it with the person's yes.
func (self *App) confirmGroupChange(page *View, act string) {
	self.t.Helper()
	asks := page.Await("what it does", func(page Snapshot) bool {
		return page.Text("change.act_id") == act && slices.Contains([]string{"confirm", "failed"}, page.Text("change.state_id"))
	})
	id := asks.Number("change.id")
	if asks.Bool("change.needs_understood") {
		page.Act("SetChangeUnderstood", id, true)
	}
	page.Await("that it can be made", func(page Snapshot) bool { return page.Bool("change.can_send") })
	page.Act("ConfirmChange", id)
	end := page.Await("that it is made", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("change.state_id"))
	})
	if end.Text("change.state_id") != "done" || end.Bool("change.waits") {
		self.t.Fatalf("%s doesn't make the change: %s", self.Name, end)
	}
	page.Act("CloseChange", id)
}

// The role follows the provider's group called name from then on. role is one of our own (auditor and others).
func (self *App) FollowGroup(role string, name string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(self.signs(), "admin", "group-roles", "follow", role, name); !strings.Contains(shown, "Done.") {
			self.t.Fatalf("ur lets no role follow the group: %s", shown)
		}
		return
	}
	page := self.Open("TeamGroupRoles")
	defer page.Close()
	group := page.Await("the group", func(page Snapshot) bool {
		return page.Row("groups", "name", name) != nil && page.Text("change_reason_id") == ""
	}).Row("groups", "name", name)
	page.Act("OpenGroup", group.Text("key"))
	roles := page.Await("the roles that can follow it", func(page Snapshot) bool { return len(page.List("roles")) != 0 && page.at("group") != nil })
	key := "built_in:" + role
	if roles.Row("roles", "key", key) == nil || roles.Row("roles", "key", "built_in:owner") != nil {
		self.t.Fatalf("%s doesn't offer the roles that can follow a group: %s", self.Name, roles)
	}
	page.Act("ChooseRole", key)
	self.confirmGroupChange(page, "follow")
	page.Await("that the role follows it", func(page Snapshot) bool {
		group := page.Row("groups", "name", name)
		return group != nil && group.Text("role.key") == key && !group.Bool("unsigned")
	})
}

// The page says that member is in the group and doesn't have its role yet.
func (self *App) AwaitWaitingForRole(member *App, group string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("naming who waits for the role", func() bool {
			_, waiting, _ := strings.Cut(self.Ur("admin", "group-roles"), "Waiting for the role of their group")
			waiting, _, _ = strings.Cut(waiting, "Left the group")
			return strings.Contains(waiting, member.Address) && strings.Contains(waiting, group)
		})
		return
	}
	page := self.Open("TeamGroupRoles")
	defer page.Close()
	page.Await("that "+member.Address+" waits", func(page Snapshot) bool {
		row := page.Row("waiting", "email", member.Address)
		return row != nil && row.Text("group") == group
	})
}

// The person gives member the role that their group stands for.
func (self *App) GiveGroupRole(member *App) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(self.signs(), "admin", "group-roles", "give", member.Address); !strings.Contains(shown, "Done.") {
			self.t.Fatalf("ur doesn't give the group's role: %s", shown)
		}
		return
	}
	page := self.Open("TeamGroupRoles")
	defer page.Close()
	row := page.Await("who waits", func(page Snapshot) bool {
		row := page.Row("waiting", "email", member.Address)
		return row != nil && row.Text("reason_id") == ""
	}).Row("waiting", "email", member.Address)
	page.Act("ChoosePerson", row.Text("key"), true)
	page.Await("that they are chosen", func(page Snapshot) bool { return page.Number("chosen_count") == 1 })
	page.Act("OpenGive")
	self.confirmGroupChange(page, "give")
}

// Whoever left the group has no role but Member's again, and nobody was asked.
func (self *App) AwaitLeftGroup(member *App) {
	self.t.Helper()
	self.UntilWithin(groupRolesWithin, "taking the role from who left the group", func() bool {
		return self.awaitPerson(member.Address, member.Address, func(row Snapshot) bool { return row.Text("key") != "" }).Text("role_id") == "member"
	})
}
