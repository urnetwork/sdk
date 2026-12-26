//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// The person's yes or no to each prompt that a platform shows from now on.
func (self *App) says(yes bool) {
	self.Person = func(ask Ask) bool { return yes }
}

// A category's login with a password, made for a site. It shows, and can be copied, only behind the device's unlock, and
// "Done with this login" ends it: its address refuses mail and it lies in Trash, from which it can be put back (DESIGN-UI.md B5,
// B6, B13; LOGIN-DONE-1 of DESIGN-THIRD-PASS.md; decisions 1102 and 1151; gate.txt rows 8, 9).
func TestJourneyLoginsPassword(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		app.MakeAddress("dana")
		label, address := app.MakeCategory("shop.example")
		password := app.NewLoginPassword(label)

		app.says(false)
		if shown := app.SeePassword(label); shown != "" {
			t.Fatalf("%s shows a password behind an unlock that its person refused", app.Name)
		}
		app.says(true)
		if shown := app.SeePassword(label); shown != password {
			t.Fatalf("%s shows another password than the one it made", app.Name)
		}
		app.Restart()
		app.AwaitOnline()
		if shown := app.SeePassword(label); shown != password {
			t.Fatalf("%s shows another password after a restart", app.Name)
		}

		app.EndLogin(label, address)
		app.Restart()
		app.AwaitOnline()
		app.PutLoginBack(label, address)
		if shown := app.SeePassword(label); shown != password {
			t.Fatalf("%s lost the password of a login that was put back", app.Name)
		}
	})
}

// Draws a password for the category's login and saves it.
func (self *App) NewLoginPassword(label string) string {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "burner", "password", self.urLogin(label), "--new")
		return self.SeePassword(label)
	}
	if self.Name == "browser" {
		seen := self.loginSheet("rotate", label)
		if len(seen.Secret) < 12 || seen.Outcome != "saved" {
			self.t.Fatalf("the sheet draws a password of %d signs and ends with %s", len(seen.Secret), seen.Outcome)
		}
		return seen.Secret
	}
	page := self.openCategory(label)
	defer page.Close()
	login := self.awaitLogin(page)
	page.Act("OpenPasswordRotation", login.Text("key"))
	page.Await("the password drawn", func(page Snapshot) bool { return page.Bool("password_rotation.can_rotate") })
	password := ""
	page.Read("NewPassword", &password)
	if len(password) < 12 {
		self.t.Fatalf("%s draws a password of %d signs", self.Name, len(password))
	}
	page.Act("RotatePassword", "Old password")
	page.Await("the password saved", func(page Snapshot) bool {
		return page.at("password_rotation") == nil || page.Text("password_rotation.task.state") == "done"
	})
	return password
}

// "Done with this login": what it will do shows first, and the person's unlock is their yes to all of it.
func (self *App) EndLogin(label string, address string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, "burner", "done", self.urLogin(label))
		if !strings.Contains(shown, "address burned") || !strings.Contains(shown, "in Trash for 30 days") {
			self.t.Fatalf("ur burner done: %s", shown)
		}
		return
	}
	if self.Name == "browser" {
		if seen := self.loginSheet("end", label); seen.Outcome != "ended" || !strings.Contains(seen.Shown, address) {
			self.t.Fatalf("the sheet of a login's end ended with %s: %s", seen.Outcome, seen.Shown)
		}
		return
	}
	page := self.openCategory(label)
	defer page.Close()
	login := self.awaitLogin(page)
	page.Act("ReviewEnd", login.Text("key"))
	shown := page.Await("what the end will do", func(page Snapshot) bool { return page.Bool("end.can_end") && page.shows(address) })
	page.Act("EndLogin", login.Text("key"), int64(shown.Number("end.version")))
	shown = page.Await("the unlock or the end", func(page Snapshot) bool {
		return page.Number("unlock.number") != 0 || page.Text("end.task.state") != "" && page.Text("end.task.state") != "running"
	})
	if shown.Number("unlock.number") != 0 {
		self.answerUnlock(page, login.Text("name"), shown)
	}
	shown = page.Await("the end", func(page Snapshot) bool {
		return page.Text("end.delete") == "done" || page.Text("end.delete") == "failed"
	})
	if shown.Text("end.delete") != "done" || shown.Text("end.burn") != "done" {
		self.t.Fatalf("%s doesn't end the login: %s", self.Name, shown)
	}
}

// The person takes the login out of Trash. Its address stays burned.
func (self *App) PutLoginBack(label string, address string) {
	self.t.Helper()
	if self.ur != nil {
		id := ""
		for _, line := range strings.Split(self.Ur("burner", "trash"), "\n") {
			if fields := strings.Fields(line); 1 < len(fields) && strings.Contains(line, address) {
				id = fields[0]
			}
		}
		if id == "" {
			self.t.Fatalf("ur burner trash lacks the login of %s", address)
		}
		self.Ur("burner", "put-back", id)
		return
	}
	page := self.openCategory(label)
	defer page.Close()
	trashed := page.Await("the login in Trash", func(page Snapshot) bool {
		return len(page.List("trash")) == 1 && page.List("trash")[0].Bool("can_put_back")
	})
	page.Act("PutBack", trashed.List("trash")[0].Text("key"))
	page.Await("the login back", func(page Snapshot) bool { return len(page.List("logins")) == 1 && len(page.List("trash")) == 0 })
}
