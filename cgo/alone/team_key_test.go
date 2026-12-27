//go:build sidecar_alone

package alone

// team_key_test.go -- a Team's key that lets servers in without a question (DESIGN-UI.md, TM3 and TM4): the role that they come in
// with, the key itself, and what the app says of a server that came by it. ur.io makes such a key in the key origin's own sheet
// alone, which shows it there once (plan/PORTING-F-team.md, "On ur.io").

import (
	"encoding/json"
	"slices"
	"strings"
)

// The Team gets a role of its own for servers and computers that nobody sits at. Whoever makes it may give it to them.
func (self *App) MakeServerRole(name string) {
	self.t.Helper()
	if self.ur != nil {
		self.StartRules()
		if shown, err := self.ur.enter(self.t.Context(), self.signs(), "acl", "role", "add", name, "--tag=servers"); err != nil {
			self.t.Fatalf("ur makes no role for servers: %v: %s", err, shown)
		}
		return
	}
	self.StartRules()
	page := self.Open("TeamRoleEdit")
	defer page.Close()
	page.Await("that a role can be made", func(page Snapshot) bool {
		return page.Text("read.state") == "content" && page.Text("edit_reason_id") == ""
	})
	page.Act("NewRole")
	page.Await("a new role", func(page Snapshot) bool { return page.at("role") != nil })
	page.Act("SetName", name)
	page.Act("SetForDevices", true)
	page.Await("its name", func(page Snapshot) bool {
		return page.Text("role.name") == name && page.Text("role.name_error_id") == "" && page.Bool("role.for_devices")
	})
	self.changeRules(func(rules *View) { rules.Act("Review") })
	page.Await("that the role is saved", func(page Snapshot) bool { return page.at("role") != nil && !page.Bool("role.new_mark") })
}

// Makes a key called name for one server, which comes in with the role and without a question. The key is shown once, and says
// before it is made whom it lets in.
func (self *App) MakeKeyThatLetsIn(name string, role string) (secret string, id string) {
	self.t.Helper()
	switch {
	case self.ur != nil:
		shown := self.UrAsPerson(self.signs(), "admin", "auth-keys", "create", "--expires=1d", "--name="+name, "--role="+role, "--pre-approved", "--network="+self.NetworkId)
		key, made := urKeyPattern.FindStringSubmatch(shown), urMadePattern.FindStringSubmatch(shown)
		if key == nil || made == nil {
			self.t.Fatalf("ur makes no key that lets servers in: %s", shown)
		}
		listed := self.UrAsPerson(nil, "admin", "auth-keys", "--network="+self.NetworkId)
		if !strings.Contains(listed, name) || !strings.Contains(listed, "lets in 1 more without a question") || strings.Contains(listed, key[1]) {
			self.t.Errorf("ur doesn't say what the key lets in, or shows it again: %s", listed)
		}
		return key[1], made[1]
	case self.Name == "browser":
		return self.makeKeyInSheet(name, role)
	}
	page := self.openWays("auth_key")
	defer page.Close()
	page.Act("OpenForm", "auth_key")
	form := page.Await("the roles that its device can have", func(page Snapshot) bool {
		return page.Text("form.state_id") == "edit" && page.Row("form.key_roles", "name", role) != nil
	})
	at, roleKey := form.Number("form.id"), form.Row("form.key_roles", "name", role).Text("key")
	if form.Text("form.pre_approved_reason_id") != "needs_role" {
		self.t.Errorf("%s offers a key that lets devices in with no role: %s", self.Name, form)
	}
	page.Act("SetUses", at, 1)
	page.Act("SetKeyName", at, name)
	page.Act("SetKeyRole", at, roleKey)
	page.Await("that its devices can come in", func(page Snapshot) bool {
		return page.Text("form.key_role.key") == roleKey && page.Text("form.pre_approved_reason_id") == ""
	})
	page.Act("SetPreApproved", at, true)
	page.Await("that it can be made", func(page Snapshot) bool {
		return page.Bool("form.pre_approved") && page.Bool("form.can_send") && page.Number("form.uses") == 1 && page.Text("form.key_name") == name
	})
	page.Act("Send", at)
	made := page.Await("the key", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("form.state_id"))
	})
	if secret = made.Text("form.secret"); secret == "" || !made.Bool("form.pre_approved") {
		self.t.Fatalf("%s makes no key that lets servers in: %s", self.Name, made)
	}
	page.Act("CloseForm", at)
	listed := page.Await("the key with what it lets in", func(page Snapshot) bool {
		row := page.Row("auth_keys", "name", name)
		return page.at("form") == nil && row != nil && row.Number("admits_until_millis") != 0 && row.Number("let_in_left") == 1
	})
	if listed.shows(secret) {
		self.t.Errorf("%s still shows the key once it is closed", self.Name)
	}
	return secret, listed.Row("auth_keys", "name", name).Text("id")
}

// The key origin's sheet, which the page only opens: the person says there what the key is for, and copies it there.
func (self *App) makeKeyInSheet(name string, role string) (secret string, id string) {
	self.t.Helper()
	if err := json.Unmarshal(self.must(&request{Op: "team_key", Args: []any{map[string]any{"name": name, "role": role, "uses": 1, "days": 1}}}), &secret); err != nil || secret == "" {
		self.t.Fatalf("ur.io makes no key that lets servers in: %v", err)
	}
	page := self.Open("TeamKeys")
	defer page.Close()
	listed := page.Await("the key with what it lets in", func(page Snapshot) bool {
		row := page.Row("keys", "name", name)
		return row != nil && row.Number("admits_until_millis") != 0 && row.Number("let_in_left") == 1
	})
	if listed.shows(secret) {
		self.t.Error("ur.io's page gets the key, which the key origin alone may show")
	}
	return secret, listed.Row("keys", "name", name).Text("id")
}

// The role's page names a server that came in, and the key that let it in.
func (self *App) AwaitLetInByKey(role string, key string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("saying which key let the server in", func() bool {
			return strings.Contains(self.Ur("acl", "role", "show", role), "let in by the key "+key)
		})
		return
	}
	page := self.Open("TeamRoles")
	defer page.Close()
	row := page.Await("the role", func(page Snapshot) bool { return page.Row("rows", "name", role) != nil }).Row("rows", "name", role)
	page.Act("OpenRole", row.Text("key"))
	page.Await("which key let the server in", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("holder_rows"), func(holder Snapshot) bool {
			return holder.Text("let_in.way_id") == "key" && holder.Text("let_in.key_name") == key
		})
	})
}
