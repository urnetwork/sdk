//go:build sidecar_alone

package alone

// journey_unsent_test.go -- journey B: what was written on a device while the one with the storage was off, and changed there too
// (DESIGN-UI.md's T45; owner decision 1466). Row storage-unsent of plan/w8/EVERY-APP.md.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The person's storage is on another device of theirs. While that one is off, their agent here changes three files; the agent
// there changes the same three before this device is back. Nothing is lost: the person sees both versions of each here, and
// says which stays.
func TestJourneyDecidesOnWhatWasntSent(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		holder := app.Beside(app.colleague())
		holder.SignUp()
		holder.SetUpWithCode()
		holder.Pay(Pro)
		holder.world.credit(t, holder.NetworkId, 5*usd)
		holder.AcceptTiers()
		holder.MakeRepository("letters")
		repoId := holder.RepositoryId("letters")
		app.SignIn(holder)
		holder.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		app.AcceptTiers()

		files := []string{"kim.txt", "lee.txt", "ann.txt"}
		change := func(who string, bot *bot, version int) {
			t.Helper()
			for _, file := range files {
				bot.Hears(evsWrite(repoId, file, "Dear friend, from "+who+"\n", version))
			}
		}
		there, here := holder.NewBot(privateModel), app.NewBot(privateModel)
		change("both", there, 0)
		// here they are read, so that a change names the version that it was made on
		for _, file := range files {
			if text, version := here.ReadRepository(repoId, file); version != 1 {
				t.Fatalf("%s's agent reads %s as %s", app.Name, file, text)
			}
		}
		holder.away(func() {
			change("here", here, 1)
			app.Quit()
		})
		holder.AwaitOnline()
		there = holder.NewBot(privateModel)
		change("there", there, 1)
		app.start()
		app.AwaitOnline()

		app.AwaitUnsent(3)
		app.TakeUnsent("kim.txt", "mine")
		app.TakeUnsent("lee.txt", "theirs")
		app.TakeUnsent("ann.txt", "both")
		app.AwaitUnsent(0)
		for file, from := range map[string]string{"kim.txt": "here", "lee.txt": "there", "ann.txt": "there", "ann (copy).txt": "here"} {
			if text, _ := there.ReadRepository(repoId, file); !strings.Contains(text, "from "+from) {
				t.Errorf("after %s's choices the storage's %s is %s", app.Name, file, text)
			}
		}
	})
}

// Waits until so many changes that were made here wait for the person's word.
func (self *App) AwaitUnsent(count int) {
	self.t.Helper()
	if self.ur != nil {
		self.Until(fmt.Sprintf("listing %d changes that weren't sent", count), func() bool {
			return strings.Count(self.Ur("storage", "conflicts"), "\n  mine: ") == count
		})
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await(fmt.Sprintf("%d changes that weren't sent", count), func(page Snapshot) bool {
		return page.Text("read.state") == "content" && page.Number("unsent_count") == float64(count)
	})
}

// The person looks at both versions of file, saves them where the app can, and takes one: mine, theirs or both.
func (self *App) TakeUnsent(file string, take string) {
	self.t.Helper()
	if self.ur != nil {
		for _, line := range strings.Split(self.Ur("storage", "conflicts"), "\n") {
			if fields := strings.Fields(line); 1 < len(fields) && fields[1] == file {
				self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "storage", "conflicts", "take", fields[0], take)
				return
			}
		}
		self.t.Fatalf("ur doesn't list %s", file)
	}
	page := self.Open("UnsentChanges")
	defer page.Close()
	shown := page.Await("both versions of "+file, func(page Snapshot) bool {
		row := page.Row("rows", "file_name", file)
		return row != nil && row.Text("theirs.device_name") != "" && len(row.List("choices")) == 3
	}).Row("rows", "file_name", file)
	key := shown.Text("key")
	if shown.Text("repository_id") == "" || shown.Text("reason_id") != "changed" || !shown.Bool("mine.for_agent") {
		self.t.Errorf("%s says of %s: %s", self.Name, file, shown)
	}
	for _, side := range []string{"mine", "theirs"} {
		if !shown.Bool(side + ".can_preview") {
			// over ur's daemon
			continue
		}
		page.Act("Preview", key, side)
		words := map[string]string{"mine": "from here", "theirs": "from there"}[side]
		page.Await("its words "+words, func(page Snapshot) bool {
			return page.Text("preview.side_id") == side && strings.Contains(page.Text("preview.text"), words)
		})
	}
	if self.Name != "browser" {
		page.Act("SaveTo", key, self.t.TempDir())
		page.Await("both versions as files", func(page Snapshot) bool {
			row := page.Row("rows", "key", key)
			return row.Text("task.act_id") == "save" && row.Text("task.state") == "done" && len(row.Texts("task.files")) == 2
		})
	}
	page.Act("Take", key, shown.Text("shown"), take)
	end := page.Await("the choice of "+take, func(page Snapshot) bool {
		row := page.Row("rows", "key", key)
		return row == nil && page.Text("answer.file_name") == file || slices.Contains([]string{"refused", "unknown"}, row.Text("task.state"))
	})
	if end.Row("rows", "key", key) != nil {
		self.t.Fatalf("%s doesn't take %s of %s: %s", self.Name, take, file, end)
	}
}
