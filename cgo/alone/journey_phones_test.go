//go:build sidecar_alone

package alone

// journey_phones_test.go -- what a phone's app has of its own, and what the other apps have in its place: this device's own
// logs for support, the recovery code before the first approval key, notices of what ended or was held while the app was
// closed, a folder of the phone for an agent, and an agent that works on behind another app. Decisions 1591 and 1593.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// S2, HELP-1: the person reads this device's logs whole before they go, with their own network and address masked, and
// support gets what they read. ur keeps one log, which it shows and sends.
func TestJourneySendsSupportThisDevicesLogs(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		page := app.openSupport()
		app.readSupportNotice(page)
		words, text := "It stops each morning "+app.NetworkId, ""
		if app.Name == "ur" {
			text = app.Ur("support", "logs")
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "support", "send", words, "--logs")
		} else {
			page.Act("OpenAttach")
			if app.Name != "browser" {
				directory := filepath.Join(app.directory, "picked")
				if err := os.MkdirAll(directory, 0o700); err != nil {
					t.Fatal(err)
				}
				page.Act("SetFileRoot", directory)
			}
			page.Await("the row for this device's logs", func(page Snapshot) bool { return page.Text("device_logs.state_id") == "off" })
			page.Act("ReadDeviceLogs")
			shown := page.Await("the logs", func(page Snapshot) bool {
				id := page.Text("device_logs.state_id")
				return id == "shown" || id == "failed"
			})
			for i := range int(shown.Number("device_logs.part_count")) {
				part := ""
				page.Read("DeviceLogsPart", &part, i)
				text += part
			}
			if text == "" || int64(len(text)) != int64(shown.Number("device_logs.byte_count")) {
				t.Fatalf("%s shows %d bytes of its logs: %s", app.Name, len(text), shown)
			}
			page.Act("AddDeviceLogs")
			page.Await("the logs among the files", func(page Snapshot) bool { return page.Text("device_logs.state_id") == "added" })
			page.Act("Attach")
			page.Await("the logs on the message", func(page Snapshot) bool {
				return page.Number("attached.checked_count") == 1 && !page.Bool("attach_open")
			})
			app.writeToSupport(page, words)
		}
		for _, own := range []string{app.NetworkId, app.Address} {
			if own != "" && strings.Contains(text, own) {
				t.Errorf("%s would send support %q in its logs", app.Name, own)
			}
		}
		app.world.awaitSupport(t, words, func(entries []supportEntry) bool {
			return len(entries) == 1 && (app.Name == "ur" && 0 < entries[0].fileByteCount() || entries[0].fileByteCount() == int64(len(text)))
		})
	})
}

// SAFE-1, START-5: this is the person's only device, and they have no recovery code. The app asks for one before it makes the
// first approval key, and makes none until they have it or say no to it. A browser offers the code in its own set-up.
func TestJourneyIsAskedForACodeBeforeTheFirstKey(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.setUpWithoutCode()
		var page *View
		switch app.Name {
		case "browser":
		case "ur":
			shown := app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "keys", "add-presence")
			if !strings.Contains(shown, "you have no recovery code") || !strings.Contains(shown, "nothing changed") {
				t.Fatalf("ur doesn't ask for a code first: %s", shown)
			}
		default:
			page = app.Open("PresenceKey")
			page.Await("the question for a code", func(page Snapshot) bool { return page.Bool("asks_recovery_code") })
			page.Act("Add")
		}
		if words := app.CreateCode(); len(words) != 12 {
			t.Fatalf("%s makes a code of %d words", app.Name, len(words))
		}
		if app.Name == "ur" {
			shown := app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "keys", "add-presence")
			if strings.Contains(shown, "you have no recovery code") {
				t.Fatalf("ur asks for a code that is there: %s", shown)
			}
			return
		}
		if page != nil {
			page.Act("Refresh")
			shown := page.Await("a device with a code", func(page Snapshot) bool { return page.Text("state_id") != "" && !page.Bool("asks_recovery_code") })
			if shown.Text("state_id") != "none" {
				t.Fatalf("%s made a key before there was a code: %s", app.Name, shown)
			}
			page.Close()
		}
		app.AddApprovalKey()
	})
}

// LIFE-7: an agent works for a while on the person's computer, and what it makes is held for them, while their app is closed.
// A phone tells of each, without a sound in the hours that they set for quiet. The other apps have it at their next start.
func TestJourneyHearsOfWhatEndedWhileItWasClosed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		app.world.credit(t, app.NetworkId, 5*usd)
		computer := app.Beside("linux")
		computer.SignIn(app)
		app.LetIn(computer, computer.AwaitWaiting())
		computer.AwaitOnline()
		app.GiveWakeToken()
		computer.AcceptTiers()
		outside := app.world.addCalendar(t, "dana-"+app.kind+"-closed", "word-for-the-app")
		computer.LinkCalendar("home", outside)
		bot := computer.NewBot(privateModel)
		bot.Script(turn{After: "say", Has: "Read them all", Text: "I read them.\n", Hold: true})
		bot.Say("Read them all.")
		bot.AwaitReply("I read them.")
		// a session that answers at once is none that somebody waits for
		time.Sleep(130 * time.Second)
		app.Quit()
		app.world.letGo(t, bot.talk)
		if notice := app.awaitNotice("finish"); app.wakePlatform() != "" {
			if notice.Text("target_id") != bot.agentId || notice.Text("reason_id") != "answered" || notice.Text("place_id") != "session" || notice.Bool("quiet") {
				t.Errorf("%s tells of the agent %s with %s", app.Name, bot.agentId, notice)
			}
			page := app.Open("NoticeSettings")
			page.Await("the notices", func(page Snapshot) bool { return len(page.List("rows")) == 4 })
			page.Act("SetQuietHours", 0, 0)
			page.Act("SetQuiet", true)
			page.Await("a quiet day", func(page Snapshot) bool { return page.Bool("quiet_on") && page.Number("quiet_to_minute") == 0 })
			page.Close()
		}

		bot.AwaitIdle()
		bot.HearAStranger()
		bot.SetReviewer("auto")
		bot.Script(turn{After: "say", Has: "a cake for Kim", Calls: webFetch(bakersPage("order"))}, reviewOf("Order a cake for Kim", "Kim eats no nuts."))
		app.Quit()
		bot.Say("Order a cake for Kim")
		if notice := app.awaitNotice("held"); app.wakePlatform() != "" && (notice.Text("link") != "needs_you" || !notice.Bool("quiet")) {
			t.Errorf("%s tells of what is held with %s", app.Name, notice)
		}
		bot.AnswerReview(stopDelivery, "Kim eats no nuts.")
	})
}

// BOT-1, REC-2: the person gives a folder of their phone to its agent, to read and then to write. What the agent changes of theirs
// waits for their yes, on the phone or in any other app, and once they take the folder back its files are all there.
func TestJourneyGivesAnAgentAFolderOfThePhone(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		phone := app
		if app.wakePlatform() == "" {
			phone = app.Beside("android")
		}
		bot := phone.StartBotOn(Compute)
		if phone != app {
			app.SignIn(phone)
			phone.LetIn(app, app.AwaitWaiting())
			app.AwaitOnline()
		}
		app.AddApprovalKey()

		folder := filepath.Join(phone.directory, "own", "Letters")
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "plan.txt"), []byte("Come at ten."), 0o600); err != nil {
			t.Fatal(err)
		}
		requireFile := func(name string, text string) {
			t.Helper()
			if content, err := os.ReadFile(filepath.Join(folder, name)); string(content) != text || text == "" && !os.IsNotExist(err) {
				t.Fatalf("%s on %s holds %q (%v), not %q", name, phone.Name, content, err, text)
			}
		}
		write := func(name string, text string) []call {
			return []call{{Name: "folder_write", Arguments: map[string]any{"folder": "Letters", "path": name, "content": text}}}
		}
		page := phone.Open("GivenFolders")
		defer page.Close()
		page.Await("no folder", func(page Snapshot) bool {
			return page.Text("read.state") == "empty" || page.Text("read.state") == "content"
		})
		page.Act("Add", "Letters", "On this phone", []byte(folder))
		given := page.Await("the folder", func(page Snapshot) bool {
			rows := page.List("rows")
			return len(rows) == 1 && rows[0].Text("state_id") == "ready" && !rows[0].Bool("is_busy")
		}).List("rows")[0]
		if given.Text("name") != "Letters" || given.Bool("can_write") {
			t.Fatalf("%s gives more than was asked for: %s", phone.Name, given)
		}

		bot.Script(
			turn{After: "say", Has: "When do they come", Calls: []call{{Name: "folder_list", Arguments: map[string]any{"folder": "Letters"}}}},
			turn{After: "result", Has: "plan.txt", Calls: []call{{Name: "folder_read", Arguments: map[string]any{"folder": "Letters", "path": "plan.txt"}}}},
			turn{After: "result", Has: "Come at ten.", Text: "They come at ten."},
			turn{After: "say", Has: "Make a list", Calls: write("list.txt", "Bread")},
			turn{After: "result", Text: "I may only read there."},
		)
		bot.Say("When do they come?")
		bot.AwaitReply("They come at ten.")
		bot.AwaitIdle()
		bot.Say("Make a list.")
		bot.AwaitReply("I may only read there.")
		bot.AwaitIdle()
		requireFile("list.txt", "")

		page.Act("SetCanWrite", given.Text("key"), true)
		page.Await("the folder to write in", func(page Snapshot) bool {
			row := page.Row("rows", "key", given.Text("key"))
			return row.Bool("can_write") && !row.Bool("is_busy")
		})
		bot.Script(
			turn{After: "say", Has: "Now make it", Calls: write("list.txt", "Bread")},
			turn{After: "result", Text: "The list is there."},
			turn{After: "say", Has: "an hour later", Calls: write("plan.txt", "Come at eleven.")},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "The plan says eleven."},
		)
		bot.Say("Now make it.")
		bot.AwaitReply("The list is there.")
		bot.AwaitIdle()
		requireFile("list.txt", "Bread")
		bot.Say("Let them come an hour later.")
		app.AwaitRequests("given_folder_change", 1)
		requireFile("plan.txt", "Come at ten.")
		app.Approve("given_folder_change", "Letters", "plan.txt")
		bot.AwaitReply("The plan says eleven.")
		requireFile("plan.txt", "Come at eleven.")

		page.Act("Remove", given.Text("key"))
		page.Await("no folder", func(page Snapshot) bool { return len(page.List("rows")) == 0 })
		requireFile("plan.txt", "Come at eleven.")
	})
}

// T1, BOT-4: the person goes to another app in the middle of an answer, and the agent does its next steps without them. A
// phone's system gives it time for that, which the person can end: then it goes on when they are back.
func TestJourneyItsBotGoesOnBehindAnotherApp(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		look := []call{{Name: "ls", Arguments: map[string]any{}}}
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Has: "Count the guests", Text: "I look at the list.\n", Hold: true, Calls: look},
			turn{After: "result", Text: "Twelve guests come."},
		)
		bot.Say("Count the guests.")
		bot.AwaitReply("I look at the list.")
		app.Leave()
		app.world.letGo(t, bot.talk)
		bot.AwaitScriptEnd()
		app.Return()
		bot.AwaitReply("Twelve guests come.")
		bot.AwaitIdle()
		if app.wakePlatform() == "" {
			return
		}

		bot.Script(
			turn{After: "say", Has: "And the tables", Text: "I count them.\n", Hold: true, Calls: look},
			turn{Text: "Three tables are enough."},
		)
		bot.Say("And the tables?")
		bot.AwaitReply("I count them.")
		app.Leave()
		app.awaitStanding("to work on behind the other app", func(standing Snapshot) bool { return standing.Text("work.state_id") == "running" })
		// Android's notice is the app's own. An iPhone's is the system's, which only says that the time is over
		stop, reason := &request{Op: "act", On: "app", Name: "StopWork"}, "stopped"
		if app.Name == "ios" {
			stop, reason = &request{Op: "act", On: "app", Name: "EndWork", Args: []any{"os"}}, "os"
		}
		app.must(stop)
		app.awaitStanding("to pause", func(standing Snapshot) bool {
			return standing.Text("work.state_id") == "paused" && standing.Text("work.reason_id") == reason
		})
		app.world.letGo(t, bot.talk)
		time.Sleep(10 * time.Second)
		if heard := bot.Heard(); heard.Left != 1 {
			t.Fatalf("%s's agent works on after its person stopped it: %+v", app.Name, heard)
		}
		app.Return()
		bot.AwaitReply("Three tables are enough.")
	})
}
