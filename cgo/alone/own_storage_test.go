//go:build sidecar_alone

package alone

// own_storage_test.go -- the network's storage in the network's own hands: a computer with ur that keeps it, a device that comes to it
// with files of its own, an export that comes back into it, and a full copy that takes its place (owner decision 1593).

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

var waitingDevicePattern = regexp.MustCompile(`(?m)^([0-9a-f-]{36})  .*waits to be let in`)

// Another computer of the person's, which began with a storage of its own as every device does on Community, has these repositories
// in it, and keeps the network's storage from now on.
func (self *App) StorageOnAComputer(repositories ...string) (holder *App) {
	self.t.Helper()
	holder = self.Beside("ur")
	holder.SignIn(self)
	holder.AwaitOnline()
	for _, name := range repositories {
		holder.MakeRepository(name)
	}
	holder.keepStorage()
	return holder
}

// This computer's own storage is the network's from now on.
func (self *App) keepStorage() {
	self.t.Helper()
	self.UrAnswering(self.signs(), "indexer", "add", "--store")
	self.Until("keeping the network's storage", func() bool { return strings.Contains(self.Ur("indexer", "ls"), "  store") })
}

// The network's storage is on another computer of the person's, with their repository "house" in it, and this device uses it too.
// Agents work on both.
func (self *App) joinHouse() (holder *App, repoId string) {
	self.t.Helper()
	self.SignUp()
	self.SetUpWithCode()
	self.world.credit(self.t, self.NetworkId, 5*usd)
	holder = self.StorageOnAComputer("house")
	holder.AcceptTiers()
	self.JoinStorage(holder)
	self.AcceptTiers()
	return holder, holder.RepositoryId("house")
}

// This computer keeps the network's storage: the one device that waits there comes in, once the person saw number here too.
func (self *App) letInToStorage(number string) {
	self.t.Helper()
	id := ""
	self.Until("asked to let the device in", func() bool {
		if found := waitingDevicePattern.FindStringSubmatch(self.Ur("devices")); found != nil {
			id = found[1]
		}
		return id != ""
	})
	shown := self.UrAnswering(self.signs(), "approve", "device", id)
	_, rest, _ := strings.Cut(shown, "Approve only if every digit matches:\n")
	if rest, _, _ = strings.Cut(rest, "approve it?"); digits(rest) != number {
		self.t.Fatalf("the storage's computer shows another number than %s: %s", number, shown)
	}
}

// The person brings this device with all that it has into the storage that holder keeps. renamed are the names that both had, which
// the page says are now two.
func (self *App) BringFilesAlong(holder *App, renamed ...string) {
	self.t.Helper()
	compare, end, shown := self.joinStorage(holder)
	if self.ur != nil {
		if !strings.Contains(shown, "Comes along: ") || !strings.Contains(shown, "Everything is in your network's storage.") {
			self.t.Fatalf("ur doesn't bring its files along: %s", shown)
		}
		for _, name := range renamed {
			if !strings.Contains(shown, name+" is now called ") {
				self.t.Errorf("ur doesn't say what became of the second %s: %s", name, shown)
			}
		}
		return
	}
	if len(compare.List("parts")) == 0 {
		self.t.Errorf("%s doesn't say what comes along: %s", self.Name, compare)
	}
	if end.Text("state_id") != "done" {
		self.t.Fatalf("%s leaves something behind, or brought nothing: %s", self.Name, end)
	}
	for _, name := range renamed {
		if end.Row("names", "name", name) == nil {
			self.t.Errorf("%s doesn't say what became of the second %s: %s", self.Name, name, end)
		}
	}
}

// The same with a device that has no files so far, of which nothing has to come along.
func (self *App) JoinStorage(holder *App) {
	self.t.Helper()
	if _, end, _ := self.joinStorage(holder); end.Text("state_id") == "done_some" {
		self.t.Fatalf("%s leaves something behind: %s", self.Name, end)
	}
}

// What the page showed at the comparison and at the end, or all that ur did.
func (self *App) joinStorage(holder *App) (compare Snapshot, end Snapshot, shown string) {
	self.t.Helper()
	if self.ur != nil {
		letIn := typed{does: func(shown string) bool {
			if !strings.Contains(shown, "waiting for the store's device to admit this one") {
				return false
			}
			_, number, _ := strings.Cut(shown, "Compare every digit with the safety number it shows.\n")
			holder.letInToStorage(digits(number)[:60])
			return true
		}}
		return nil, nil, self.UrAnswering([]typed{{prompt: "Do the numbers match? [y/N] ", answer: "y"}, letIn}, "storage", "join")
	}
	page := self.Open("StorageJoin")
	defer page.Close()
	compare = page.Await("the number of the network's storage", func(page Snapshot) bool {
		return page.Text("state_id") == "compare" && page.Bool("can_answer") && len(digits(page.Text("number_text"))) == 60
	})
	page.Act("Answer", compare.Number("number_version"), true)
	page.Await("that the storage's device lets it in", func(page Snapshot) bool { return page.Text("state_id") == "let_in" })
	holder.letInToStorage(digits(compare.Text("number_text")))
	end = page.Await("that it uses the network's storage", func(page Snapshot) bool {
		return slices.Contains([]string{"", "done", "done_some"}, page.Text("state_id")) && page.Text("act_id") == ""
	})
	if end.Text("state_id") != "" {
		page.Act("Done")
	}
	return compare, end, ""
}

// The person brings all of a lost device's export back into the storage in use, by the 12 words of that device. The words count only
// after some days, as everywhere, and the page keeps what was picked until then.
func (self *App) BringExportBack(export *Export, words []string) {
	self.t.Helper()
	if self.ur != nil {
		typedWords := typed{prompt: "recovery code (12 words): ", answer: strings.Join(words, " ")}
		shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, typedWords}, "storage", "import", export.path)
		if !strings.Contains(shown, "The words are right.") {
			self.t.Fatalf("ur doesn't take the words: %s", shown)
		}
		self.requireNowhere(words)
		self.AfterDays(recoveryDays)
		self.AwaitOnline()
		shown = self.UrAnswering([]typed{typedWords, {prompt: "or Enter to stop:", answer: "all"}}, "storage", "import", "--go-on")
		if !strings.Contains(shown, "is back") {
			self.t.Fatalf("ur doesn't bring the export back: %s", shown)
		}
		return
	}
	page := self.Open("StorageBringBack")
	page.Await("that an export can be picked", func(page Snapshot) bool { return page.Bool("can_pick") })
	page.CheckExport(export)
	open := func(page *View) {
		self.t.Helper()
		page.Await("that the export asks for its words", func(page Snapshot) bool { return page.Text("state_id") == "words" && page.Bool("can_open") })
		var taken bool
		if page.Read("Open", &taken, strings.Join(words, " ")); !taken {
			self.t.Fatalf("%s doesn't take the words", self.Name)
		}
	}
	open(page)
	page.Await("that the words count later", func(page Snapshot) bool {
		return page.Text("state_id") == "let_in" && page.Number("admits_at_millis") != 0
	})
	page.Close()
	self.requireNowhere(words)
	self.AfterDays(recoveryDays)
	self.AwaitOnline()
	page = self.Open("StorageBringBack")
	defer page.Close()
	open(page)
	page.Await("what isn't in the storage", func(page Snapshot) bool { return page.Text("state_id") == "choose" && len(page.List("rows")) != 0 })
	page.Act("ChooseAll", true)
	page.Await("that it can come back", func(page Snapshot) bool { return page.Bool("can_bring") && page.Number("chosen_count") != 0 })
	page.Act("Bring")
	end := page.Await("that it came back", func(page Snapshot) bool { return page.Text("state_id") == "done" && page.Text("act_id") == "" })
	for _, row := range end.List("rows") {
		if row.Text("stayed_id") != "" {
			self.t.Errorf("%s leaves something out: %s", self.Name, row)
		}
	}
	page.Act("Done")
}

// The person has the computer keep a full copy, and waits until it has one.
func (self *App) KeepCopyOn(computer *App) {
	self.t.Helper()
	if self.ur != nil {
		id := computer.sidecarId()
		// a device is asked first whether it can keep one
		self.Until("offered a copy on the computer", func() bool {
			_, rest, _ := strings.Cut(self.Ur("storage", "copies"), "ur storage copies add <device>")
			return strings.Contains(rest, id)
		})
		self.UrAnswering(self.signs(), "storage", "copies", "add", id)
		self.Until("told that the computer has a copy", func() bool { return strings.Contains(self.Ur("storage", "copies"), "Copied until ") })
		return
	}
	page := self.Open("StorageCopies")
	defer page.Close()
	key := ""
	page.Await("that the computer can keep a copy", func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if row.Text("group_id") == "other" && row.Text("action_id") == "add" && !row.Bool("this_device") {
				key = row.Text("key")
			}
		}
		return key != ""
	})
	page.Act("Add", key)
	page.Await("that the computer has a copy", func(page Snapshot) bool {
		row := page.Row("rows", "key", key)
		return row != nil && row.Text("state_id") == "current" && row.Number("current_at_millis") != 0
	})
}

// The device that kept the network's storage is lost, and the person has the computer's copy take its place. Nobody can give a
// device up before it was silent for some minutes, so that is waited for.
func (self *App) UseCopy() {
	self.t.Helper()
	offered := func(is func() bool) {
		self.t.Helper()
		for end := time.Now().Add(4 * waitTimeout); !is(); time.Sleep(10 * time.Second) {
			if !time.Now().Before(end) {
				self.t.Fatalf("%s doesn't offer the copy in the lost device's place; seen last: %s", self.Name, self.lastSeen())
			}
		}
	}
	if self.ur != nil {
		offered(func() bool { return strings.Contains(self.Ur("storage", "copies"), "ur storage copies use <device>") })
		shown := ""
		offered(func() bool {
			var err error
			// the person may have to remove the lost device by a second yes
			answers := []typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true), {prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}
			for i := range answers {
				answers[i].optional = 0 < i
			}
			shown, err = self.ur.enter(self.t.Context(), answers, "storage", "copies", "use")
			return err == nil
		})
		if !strings.Contains(shown, "The copy is from ") {
			self.t.Errorf("ur doesn't say when the copy is from: %s", shown)
		}
		return
	}
	page := self.Open("StorageCopies")
	defer page.Close()
	key := ""
	offered(func() bool {
		for _, row := range page.Now().List("rows") {
			if row.Text("action_id") == "take_over" {
				key = row.Text("key")
			}
		}
		return key != ""
	})
	page.Act("AskTakeOver", key)
	asks := page.Await("what the copy lacks", func(page Snapshot) bool { return page.Bool("take_over_question.can_confirm") })
	if asks.Number("take_over_question.current_at_millis") == 0 || !asks.Bool("take_over_question.missing_known") {
		self.t.Errorf("%s doesn't say what is lost: %s", self.Name, asks)
	}
	page.Act("ConfirmTakeOver", asks.Number("take_over_question.question_version"))
	end := page.Await("that the copy has the lost device's place", func(page Snapshot) bool {
		return slices.Contains([]string{"waits", "done"}, page.Text("take_over_id")) && page.Text("act_id") == ""
	})
	if end.Text("take_over_id") == "waits" {
		page.Act("RemoveLost")
		page.Await("that the lost device is removed", func(page Snapshot) bool { return page.Text("take_over_id") == "done" })
	}
}
