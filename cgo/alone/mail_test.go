//go:build sidecar_alone

package alone

// mail_test.go -- what a person does with their mail in every app alike: in its Mail pages, and in ur with ur mail and ur burner.
// An act that asks for the person's yes returns while it waits; the person gives the yes on the app's Approvals page and does the
// act again, but where "Send when approved" is on. ur asks in the command itself.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Where the person's mail begins: an account old enough to mail the internet, the set-up done and an approval key made.
func (self *App) startMail() {
	self.t.Helper()
	self.SignUp()
	// before anything reads how old the account is
	self.world.age(self.t, self.NetworkId, 8)
	self.world.boughtData(self.t, self.NetworkId)
	self.SetUp()
	self.AddApprovalKey()
}

// The folder of ur's person where they keep a file of theirs, and any app's downloads.
func (self *App) file(name string, content []byte) string {
	self.t.Helper()
	path := filepath.Join(self.directory, "own", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		self.t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		self.t.Fatal(err)
	}
	return path
}

// What the app names a file by that the person picked: its path, and in the browser what the page's Worker calls it.
func (self *App) handOver(path string) (name string) {
	self.t.Helper()
	if self.Name != "browser" {
		return path
	}
	if err := json.Unmarshal(self.must(&request{Op: "put_file", Args: []any{path}}), &name); err != nil {
		self.t.Fatal(err)
	}
	return name
}

func contentIs(page Snapshot) bool { return page.Text("read.state") == "content" }

// Mail finds what it works on some time after the app's start, half a minute at most. Until then a button does nothing and the page
// says so, and the person presses it again.
func (self *View) pressing(what string, press func(), is func(page Snapshot) bool) Snapshot {
	self.app.t.Helper()
	unready := func(page Snapshot) bool {
		return slices.ContainsFunc([]string{"task.error_id", "create.result_error_id", "new_inbox.form.result_error_id"}, func(path string) bool { return page.Text(path) == "MAIL_UNAVAILABLE" })
	}
	for end := time.Now().Add(time.Minute); ; time.Sleep(3 * time.Second) {
		press()
		page := self.Await(what, func(page Snapshot) bool { return is(page) || unready(page) })
		if !unready(page) || !time.Now().Before(end) {
			return page
		}
	}
}

// Presses the button once more that the person's answer in Approvals was for, as the app tells them to ("After you approve it there,
// try again."), and again while the page still waits: the answer reaches the act some moments after Approvals took it, and from
// another device up to half a minute later. A press before that finds the same request and asks for nothing new.
func (self *View) pressingAnswered(what string, press func(), at func(page Snapshot) string) Snapshot {
	self.app.t.Helper()
	for end := time.Now().Add(time.Minute); ; {
		press()
		// until the press is taken the page shows the answer of the one before
		time.Sleep(time.Second)
		page := self.Await(what, func(page Snapshot) bool { return at(page) != "" })
		if at(page) != "waiting" {
			return page
		}
		if !time.Now().Before(end) {
			self.app.t.Fatalf("%s still waits a minute after its person's answer for %s: %s", self.app.Name, what, page)
		}
	}
}

// Does act, which waits for the person's yes: gives it for action and does it once more. begin presses the button, and at reads
// where that stands: "done", "waiting", or "" for neither yet. The one yes is enough.
func (self *App) approving(page *View, action string, shows string, begin func(), at func(page Snapshot) string) Snapshot {
	self.t.Helper()
	asked := page.pressing("the answer to "+action, begin, func(page Snapshot) bool { return at(page) != "" })
	if at(asked) != "waiting" {
		self.t.Fatalf("%s should ask before %s: %s", self.Name, action, asked)
	}
	self.Approve(action, shows)
	end := page.pressingAnswered(action+", once approved", begin, at)
	if at(end) != "done" {
		self.t.Fatalf("%s doesn't do %s after its person's yes: %s", self.Name, action, end)
	}
	self.requireNoRequest(action)
	return end
}

// As approving, with the person's no: act, done once more, ends refused.
func (self *App) refusing(page *View, action string, shows string, begin func(), at func(page Snapshot) string) {
	self.t.Helper()
	asked := page.pressing("the answer to "+action, begin, func(page Snapshot) bool { return at(page) != "" })
	if at(asked) != "waiting" {
		self.t.Fatalf("%s should ask before %s: %s", self.Name, action, asked)
	}
	self.Refuse(action, shows)
	end := page.pressingAnswered(action+", once refused", begin, at)
	if at(end) != "refused" {
		self.t.Fatalf("%s does %s after its person's no: %s", self.Name, action, end)
	}
	self.requireNoRequest(action)
}

// ur's command that needs an approval asks for it where it is typed, after answers: the person's yes is this computer's unlock.
func (self *App) urApproving(shows string, answers []typed, args ...string) string {
	self.t.Helper()
	unlock := self.unlocking(true)
	shown := self.UrAnswering(append(slices.Clone(answers), unlock), args...)
	// before the yes, not in what the command says of its end
	if asked, _, _ := strings.Cut(shown, unlock.prompt); !strings.Contains(asked, shows) {
		self.t.Errorf("ur %s asks and doesn't show %q: %s", strings.Join(args, " "), shows, shown)
	}
	return shown
}

// As urApproving, with the person's no: the command does nothing. The request that is left takes a no too, and nothing asks again.
func (self *App) urRefusing(action string, answers []typed, args ...string) {
	self.t.Helper()
	if shown, err := self.ur.enter(self.t.Context(), append(slices.Clone(answers), self.unlocking(false)), args...); err == nil {
		self.t.Fatalf("ur %s does %s after its person's no: %s", strings.Join(args, " "), action, shown)
	}
	if strings.Contains(self.Ur("approve"), "request "+action) {
		self.Refuse(action)
	}
	self.requireNoRequest(action)
}

func taskAt(page Snapshot, path string) string {
	switch state := page.Text(path + ".state"); state {
	case "done", "waiting":
		return state
	case "refused", "unknown":
		return state
	}
	return ""
}

// Mail is off on a new network. Burner's home says so and leads to its settings, where the person turns it on (B1, B21). ur does it with
// the first address.
func (self *App) turnMailOn(home *View) {
	self.t.Helper()
	page := self.Open("MailRecords")
	defer page.Close()
	page.Await("the switch for mail", func(page Snapshot) bool { return page.Bool("can_turn_on") && !page.Bool("turned_off") })
	if end := page.pressing("mail on", func() { page.Act("TurnOnMail") }, func(page Snapshot) bool {
		state := taskAt(page, "task")
		return state != "" && state != "waiting"
	}); taskAt(end, "task") != "done" {
		self.t.Fatalf("%s doesn't turn mail on: %s", self.Name, end)
	}
	home.Await("mail as on", func(page Snapshot) bool { return page.Text("body") == "mail" })
}

// Burner's home with the network's mail on.
func (self *App) openMail() (home *View) {
	self.t.Helper()
	home = self.Open("BurnerHome")
	if home.Await("where its mail stands", func(page Snapshot) bool { return page.Text("body") != "" }).Text("body") == "off" {
		self.turnMailOn(home)
	}
	return home
}

// An address of the person's own, name@ their network's: the first in Create your address (B2), and mail on with it, and each other in
// New inbox (B9).
func (self *App) MakeAddress(name string) string {
	self.t.Helper()
	if self.ur != nil {
		answers := []typed{self.unlocking(true)}
		if !self.ur.receives {
			// once more, with the first address, for this computer to receive the mail
			answers = append(answers, self.unlocking(true))
		}
		shown := self.UrAnswering(answers, "mail", "address", "add", name)
		self.ur.receives = true
		if strings.Contains(shown, "waits for an approval") {
			self.t.Errorf("ur sends its person to approve what they approved: %s", shown)
		}
		for _, word := range strings.Fields(shown) {
			if strings.HasPrefix(word, name+"@") {
				return word
			}
		}
		self.t.Fatalf("ur makes no address: %s", shown)
	}
	home := self.openMail()
	defer home.Close()
	form, edit, create := "create", "EditName", "CreateAddress"
	if home.Await("a form for an address", func(page Snapshot) bool { return page.at("create") != nil || page.Bool("can_add_inbox") }).Bool("can_add_inbox") {
		form, edit, create = "new_inbox.form", "EditNewInbox", "CreateInbox"
		home.Act("OpenNewInbox")
	}
	home.Act(edit, name)
	home.Await("the name", func(page Snapshot) bool { return page.Text(form+".text") == name && page.Bool(form+".can_create") })
	address := ""
	self.approving(home, "alias_create", name, func() { home.Act(create) }, func(page Snapshot) string {
		for _, inbox := range page.List("inboxes") {
			if strings.HasPrefix(inbox.Text("address"), name+"@") {
				address = inbox.Text("address")
				return "done"
			}
		}
		if result := page.Text(form + ".result"); (result == "waiting" || result == "refused") && !page.Bool(form+".creating") {
			return result
		}
		return ""
	})
	return address
}

// This device takes the network's mail, which its person allows once. ur asked with the first address.
func (self *App) AllowReceiving() {
	self.t.Helper()
	switch self.Name {
	case "ur":
		return
	case "browser":
		page := self.Open("MailReceiving")
		defer page.Close()
		page.Await("its button", func(page Snapshot) bool { return page.Bool("can_ask") || page.Text("state_id") == "asked" })
		page.Act("Ask")
	}
	self.Approve("listen")
}

// The key of the category for site, new with its login (B5).
func (self *App) MakeCategory(site string) (label string, address string) {
	self.t.Helper()
	return self.makeCategory(site, func(*View) {})
}

// Makes a category for site as MakeCategory does, and has a password drawn and saved for its login on the page that says it was made
// (B8a), as a login that has none yet gets its first in an app. ur and ur.io's sheet draw a login's first password as each later one.
func (self *App) MakeLogin(site string) (label string, address string) {
	self.t.Helper()
	first := ""
	label, address = self.makeCategory(site, func(page *View) {
		page.Await("the way to a password", func(page Snapshot) bool { return page.Bool("created.can_add_password") })
		page.Act("AddPassword")
		page.Await("the login's password", func(page Snapshot) bool {
			return page.Bool("created.has_password") && page.Text("created.password_task.state") == "done"
		})
		page.Read("NewPassword", &first)
		if len(first) < 12 {
			self.t.Fatalf("%s draws a password of %d signs", self.Name, len(first))
		}
	})
	return label, address
}

func (self *App) makeCategory(site string, made func(page *View)) (label string, address string) {
	self.t.Helper()
	// what the person says yes to is the address' name, which is the site's
	name, _, _ := strings.Cut(site, ".")
	if self.ur != nil {
		shown := self.urApproving(name, nil, "burner", "create", site)
		for _, word := range strings.Fields(shown) {
			if _, domain, found := strings.Cut(word, "@"); found {
				label, _, _ = strings.Cut(domain, ".")
				return label, word
			}
		}
		self.t.Fatalf("ur makes no category: %s", shown)
	}
	page := self.Open("NewCategory")
	defer page.Close()
	page.Act("EditSite", site)
	page.Await("Create", func(page Snapshot) bool { return page.Bool("can_create") })
	end := self.approving(page, "alias_create", name, func() { page.Act("Create") }, func(page Snapshot) string {
		if page.Text("created.label") != "" {
			return "done"
		}
		return taskAt(page, "task")
	})
	if self.Name != "browser" {
		made(page)
	}
	return end.Text("created.label"), end.Text("created.address")
}

// The message with subject in any inbox, group or category, once it is there: its id.
func (self *App) AwaitMail(subject string) string {
	self.t.Helper()
	if self.ur != nil {
		return self.awaitUrMail(subject)
	}
	list := self.Open("MailList")
	defer list.Close()
	list.Act("ShowAllInboxes")
	return self.awaitRow(list, subject)
}

func (self *App) awaitRow(list *View, subject string) string {
	self.t.Helper()
	key := ""
	list.Await(fmt.Sprintf("the message %q", subject), func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if row.Text("subject") == subject {
				key = row.Text("key")
			}
		}
		return key != ""
	})
	return key
}

// Waits for what ur, or a page that is opened again and again, shows.
func (self *App) awaitUr(what string, is func() bool) {
	self.t.Helper()
	for end := time.Now().Add(waitTimeout); !is(); time.Sleep(time.Second) {
		if !time.Now().Before(end) {
			self.t.Fatalf("%s waited for %s", self.Name, what)
		}
	}
}

type urMessage struct {
	Id      string `json:"id"`
	Subject string `json:"subject"`
}

func (self *App) urMail(args ...string) []*urMessage {
	self.t.Helper()
	list := &struct {
		Messages []*urMessage `json:"messages"`
	}{}
	listed := self.Ur(append([]string{"mail", "ls", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(listed), list); err != nil {
		self.t.Fatalf("ur mail ls: %v: %s", err, listed)
	}
	return list.Messages
}

func (self *App) awaitUrMail(subject string) string {
	self.t.Helper()
	id := ""
	self.awaitUr("the message "+subject, func() bool {
		messages := self.urMail()
		index := slices.IndexFunc(messages, func(message *urMessage) bool { return message.Subject == subject })
		if 0 <= index {
			id = messages[index].Id
		}
		return 0 <= index
	})
	return id
}

// No message with subject is in any folder.
func (self *App) requireNoMail(subject string) {
	self.t.Helper()
	if self.ur != nil {
		if slices.ContainsFunc(self.urMail("--folder=all"), func(message *urMessage) bool { return message.Subject == subject }) {
			self.t.Fatalf("ur has the message %q", subject)
		}
		return
	}
	list := self.Open("MailList")
	defer list.Close()
	list.Act("ShowAllInboxes")
	for _, folder := range []string{"inbox", "spam", "archive", "trash"} {
		list.Act("ShowFolder", folder)
		page := list.Await("its folder "+folder, func(page Snapshot) bool {
			return page.Text("folder") == folder && (contentIs(page) || page.Text("read.state") == "empty")
		})
		for _, row := range page.List("rows") {
			if row.Text("subject") == subject {
				self.t.Fatalf("%s has the message %q in %s", self.Name, subject, folder)
			}
		}
	}
}

// The person opens the message and sees each of shows.
func (self *App) ReadMail(id string, shows ...string) {
	self.t.Helper()
	if self.ur != nil {
		read := self.Ur("mail", "read", id)
		for _, text := range shows {
			if !strings.Contains(read, text) {
				self.t.Fatalf("ur mail read lacks %q: %s", text, read)
			}
		}
		return
	}
	page := self.Open("MailMessage")
	defer page.Close()
	page.Act("ShowMessage", id)
	page.Await(fmt.Sprintf("a message with %q", shows), func(page Snapshot) bool {
		return page.Text("message.id") == id && contentIs(page) && !slices.ContainsFunc(shows, func(text string) bool { return !page.shows(text) })
	})
}

// Saves the message's one file, and answers what it holds.
func (self *App) SaveFile(id string, name string) []byte {
	self.t.Helper()
	folder := filepath.Dir(self.file("saved/begun", nil))
	path := filepath.Join(folder, name)
	if self.ur != nil {
		self.Ur("mail", "save", id, "--into="+folder)
	} else {
		page := self.Open("MailMessage")
		defer page.Close()
		page.Act("ShowMessage", id)
		shown := page.Await("its file", func(page Snapshot) bool { return len(page.List("files")) == 1 })
		file := shown.List("files")[0]
		if self.Name == "browser" {
			page.Act("SaveFile", id, int(file.Number("number")))
			saved := page.Await("the file to save", func(page Snapshot) bool { return page.Text("saved_file.path") != "" })
			self.must(&request{Op: "take_file", Args: []any{saved.Text("saved_file.path"), path}})
			content, err := os.ReadFile(path)
			if err != nil {
				self.t.Fatal(err)
			}
			return content
		}
		copied := struct {
			Name    string `json:"name"`
			Path    string `json:"path"`
			ErrorId string `json:"error_id"`
		}{}
		page.Read("ReadFile", &copied, id, int(file.Number("number")), folder)
		if copied.ErrorId != "" || copied.Name != name {
			self.t.Fatalf("%s saves the file with %+v", self.Name, copied)
		}
		path = copied.Path
	}
	content, err := os.ReadFile(path)
	if err != nil {
		self.t.Fatal(err)
	}
	return content
}

// The person looks for text in all their mail.
func (self *App) FindMail(text string, id string) {
	self.t.Helper()
	if self.ur != nil {
		if found := self.Ur("mail", "search", text); !strings.Contains(found, id) {
			self.t.Fatalf("ur mail search %s: %s", text, found)
		}
		return
	}
	page := self.Open("MailSearch")
	defer page.Close()
	page.Act("SetText", text)
	page.Await("the message in what it found", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("matches"), func(match Snapshot) bool { return match.Text("message_id") == id })
	})
}

// A mail that the person writes.
type draft struct {
	// the message it answers, "" for a new one to To with Subject
	answers string
	from    string
	to      string
	subject string
	text    string
	// a file of theirs, "" for none
	file string
}

// The page of a message being written, with all of draft in it.
func (self *App) writeMail(draft *draft, sendWhenApproved bool) *View {
	self.t.Helper()
	page := self.Open("MailCompose")
	if draft.answers != "" {
		page.Act("Reply", draft.answers)
	} else {
		page.Act("Write", draft.from)
	}
	page.Await("the form", func(page Snapshot) bool { return page.Text("state") == "form" })
	if draft.answers == "" {
		page.Act("SetRecipientText", "to", draft.to, 1)
		page.Act("EnterRecipients", "to")
		page.Act("SetSubject", draft.subject, 1)
	}
	page.Act("SetText", draft.text, 1)
	if draft.file != "" {
		self.attach(page, draft.file)
		page.Await("the file", func(page Snapshot) bool {
			return len(page.List("files")) == 1 && !page.List("files")[0].Bool("reading")
		})
	}
	page.Act("SetSendWhenApproved", sendWhenApproved)
	page.Await("Send", func(page Snapshot) bool {
		return page.Bool("can_send") && page.Bool("send_when_approved") == sendWhenApproved
	})
	return page
}

// The app's own way to a file that the person picks: a phone and the Mac copy it first, and the copy is gone once it is attached.
func (self *App) attach(page *View, path string) {
	self.t.Helper()
	name := filepath.Base(path)
	row := ""
	switch self.Name {
	case "browser":
		page.Read("ExpectCopy", &row, name)
		page.Act("AttachExpected", row, self.handOver(path))
	case "ios", "mac", "android":
		content, err := os.ReadFile(path)
		if err != nil {
			self.t.Fatal(err)
		}
		page.Read("ExpectCopy", &row, name)
		page.Act("AttachExpected", row, self.file("copy-"+name, content))
	default:
		page.Act("AttachFile", name, path)
	}
}

// ur's command for draft.
func (self *App) urSend(draft *draft) []string {
	self.t.Helper()
	args := []string{"mail", "send", "--to=" + draft.to, "--from=" + draft.from, "--subject=" + draft.subject}
	if draft.answers != "" {
		args = []string{"mail", "reply", draft.answers}
	}
	args = append(args, "--file="+self.file("text.txt", []byte(draft.text+"\n")))
	if draft.file != "" {
		args = append(args, "--attach="+draft.file)
	}
	return args
}

// Where the message being written stands: "done" once it left the page, "waiting" for the person, "refused", or "" for none of them.
func sendingAt(page Snapshot) string {
	switch {
	case page.Text("state") == "sent":
		return "done"
	case page.Bool("refused"):
		return "refused"
	case page.Bool("waiting"):
		return "waiting"
	}
	return ""
}

// The person sends draft to the internet and says yes. With sendWhenApproved the yes sends it, and without it Send does, pressed
// again. ur's own way is the first.
func (self *App) SendApproved(draft *draft, sendWhenApproved bool) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, self.urSend(draft)...)
		return
	}
	page := self.writeMail(draft, sendWhenApproved)
	defer page.Close()
	page.Act("Send")
	page.Await("it waits for the person", func(page Snapshot) bool {
		return page.Bool("on_approval") && sendWhenApproved || page.Bool("waiting") && !sendWhenApproved
	})
	self.Approve("mail_send", shopDomain)
	if !sendWhenApproved {
		if end := page.pressingAnswered("the message, once approved", func() { page.Act("Send") }, sendingAt); sendingAt(end) != "done" {
			self.t.Fatalf("%s doesn't send what its person approved: %s", self.Name, end)
		}
	}
	self.requireNoRequest("mail_send")
	page.Await("it is sent", func(page Snapshot) bool {
		return page.Text("state") == "sent" && (page.Text("sent.state") == "on_way" || page.Text("sent.state") == "sent")
	})
}

// The person sends draft and says no. Send, pressed again, sends nothing.
func (self *App) SendRefused(draft *draft, sendWhenApproved bool) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(false)}, self.urSend(draft)...); err == nil {
			self.t.Fatalf("ur mail send after the person's no: %s", shown)
		}
		return
	}
	page := self.writeMail(draft, sendWhenApproved)
	defer page.Close()
	page.Act("Send")
	page.Await("it waits for the person", func(page Snapshot) bool { return page.Bool("on_approval") || page.Bool("waiting") })
	self.Refuse("mail_send", shopDomain)
	if !sendWhenApproved {
		page.pressingAnswered("the message, once refused", func() { page.Act("Send") }, sendingAt)
	}
	end := page.Await("the no", func(page Snapshot) bool { return sendingAt(page) == "refused" || sendingAt(page) == "done" })
	if sendingAt(end) != "refused" {
		self.t.Fatalf("%s sends what its person refused: %s", self.Name, end)
	}
	self.requireNoRequest("mail_send")
}

// A page of the category label, with its logins read.
func (self *App) openCategory(label string) *View {
	self.t.Helper()
	page := self.Open("MailCategory")
	page.Act("ShowCategory", label)
	page.Await("the category", func(page Snapshot) bool { return page.Text("label") == label && contentIs(page) })
	return page
}

// The person's answer to the prompt that an app shows itself for a secret, given to the page as the app gives it.
func (self *App) answerUnlock(page *View, name string, shown Snapshot) {
	self.t.Helper()
	page.Act("Unlocked", int64(shown.Number("unlock.number")), self.Person(Ask{Kind: "unlock", Act: shown.Text("unlock.secret"), Subject: name}))
}

// The password of the category's one login, as the person looks at it and copies it, "" where it doesn't show.
func (self *App) SeePassword(label string) string {
	self.t.Helper()
	if self.ur != nil {
		unlocks := self.Person(Ask{Kind: "unlock", Act: "password", Subject: label})
		shown, err := self.ur.enter(self.t.Context(), []typed{self.unlocking(unlocks)}, "burner", "password", self.urLogin(label))
		_, shown, _ = strings.Cut(shown, "Password: ")
		lines := strings.Fields(shown)
		if err != nil || len(lines) == 0 {
			return ""
		}
		return lines[len(lines)-1]
	}
	if self.Name == "browser" {
		seen := self.loginSheet("show", label)
		if seen.Copied != seen.Secret {
			self.t.Errorf("the sheet copies another password than the one it shows")
		}
		return seen.Secret
	}
	page := self.openCategory(label)
	defer page.Close()
	login := self.awaitLogin(page)
	// on Windows and Linux the app's daemon has the system ask (showUnlocks)
	page.Act("Reveal", login.Text("key"), "password")
	shown := page.Await("the unlock", func(page Snapshot) bool {
		return page.Number("unlock.number") != 0 || page.Number("reveal.number") != 0
	})
	if shown.Number("unlock.number") != 0 {
		self.answerUnlock(page, login.Text("name"), shown)
		shown = page.Await("what the unlock shows", func(page Snapshot) bool {
			return page.Number("unlock.number") == 0 && page.at("unlock") == nil && (page.Number("reveal.number") != 0 || page.at("reveal") == nil)
		})
	}
	if shown.Number("reveal.number") == 0 {
		return ""
	}
	shown = page.Await("the password", func(page Snapshot) bool {
		return page.at("reveal") == nil || page.Text("reveal.read.state") != "loading" && page.Text("reveal.read.state") != ""
	})
	if shown.Text("reveal.read.state") != "content" {
		return ""
	}
	password := ""
	page.Read("RevealedText", &password, int64(shown.Number("reveal.number")))
	return password
}

// What the person saw in the key origin's own sheet for the category's one login, which ur.io's page never learns.
type loginSeen struct {
	Outcome string `json:"outcome"`
	Shown   string `json:"shown"`
	Secret  string `json:"secret"`
	Copied  string `json:"copied"`
}

// ur.io: the person opens the login's sheet for purpose, show, rotate or end, and their passkey stands for the unlock.
func (self *App) loginSheet(purpose string, label string) (seen *loginSeen) {
	self.t.Helper()
	page := self.openCategory(label)
	defer page.Close()
	login := self.awaitLogin(page)
	if err := json.Unmarshal(self.must(&request{Op: "login_sheet", Name: purpose, Args: []any{label, login.Text("key")}}), &seen); err != nil {
		self.t.Fatal(err)
	}
	return seen
}

func (self *App) awaitLogin(page *View) Snapshot {
	self.t.Helper()
	shown := page.Await("its login", func(page Snapshot) bool { return len(page.List("logins")) == 1 })
	return shown.List("logins")[0]
}

// ur's name for the one login of the category.
func (self *App) urLogin(label string) string {
	self.t.Helper()
	for _, line := range strings.Split(self.Ur("burner", "logins"), "\n") {
		if fields := strings.Fields(line); 1 < len(fields) && strings.Contains(line, "@"+label+".") {
			return fields[0]
		}
	}
	self.t.Fatalf("ur lists no login of %s", label)
	return ""
}

func requireAlike(self *App, what string, got []byte, want []byte) {
	self.t.Helper()
	if !bytes.Equal(got, want) {
		self.t.Fatalf("%s: %s is %q, not %q", self.Name, what, got, want)
	}
}

// The person blocks who sent the message (B26): their next mail is refused.
func (self *App) BlockSender(id string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "mail", "block", id)
		return
	}
	page := self.Open("MailCleanup")
	defer page.Close()
	page.Act("ShowSender", id)
	shown := page.Await("who sent it", func(page Snapshot) bool {
		return page.Text("page") == "sender" && len(page.List("cards")) == 1 && contentIs(page)
	})
	page.Act("BlockSender", shown.List("cards")[0].Text("key"))
	end := page.Await("the block", func(page Snapshot) bool {
		return page.Text("page") == "done" || page.Text("failed_error_id") != "" || page.Text("task.error_id") != ""
	})
	if end.Text("page") != "done" || end.Number("blocked_count") != 1 {
		self.t.Fatalf("%s doesn't block the sender: %s", self.Name, end)
	}
}

// The person takes the block of the sender back (B25).
func (self *App) UnblockSender(address string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("mail", "blocked"); !strings.Contains(shown, address) {
			self.t.Fatalf("ur mail blocked: %s", shown)
		}
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "mail", "unblock", address)
		return
	}
	page := self.Open("MailBlocked")
	defer page.Close()
	key := ""
	page.Await("the blocked sender", func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if row.Bool("can_unblock") && row.shows(address) {
				key = row.Text("key")
			}
		}
		return key != ""
	})
	page.Act("Unblock", key)
	page.Await("the end of the block", func(page Snapshot) bool {
		return !slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool {
			return row.Text("key") == key && (row.Bool("can_unblock") || row.Text("task.state") == "running")
		})
	})
}

// The person asks the list that sent the message to stop, and approves that.
func (self *App) Unsubscribe(id string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, "mail", "unsubscribe", id)
		return
	}
	page := self.Open("MailMessage")
	defer page.Close()
	page.Act("ShowMessage", id)
	page.Await("the list's button", func(page Snapshot) bool { return page.Text("message.id") == id && page.Bool("unsubscribe.can_send") })
	state := func(page Snapshot) string {
		switch state := page.Text("unsubscribe.state"); state {
		case "sent", "queued":
			return "done"
		case "", "offered", "sending":
			return ""
		default:
			return state
		}
	}
	unsubscribe := func() {
		if self.Name == "browser" {
			page.Act("UnsubscribeFrom", id)
		} else {
			page.Act("Unsubscribe")
		}
	}
	self.approving(page, "mail_unsubscribe", "lists."+shopDomain, unsubscribe, state)
}
