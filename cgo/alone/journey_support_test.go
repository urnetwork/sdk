//go:build sidecar_alone

package alone

// journey_support_test.go -- the conversation with support (DESIGN-UI.md S1 to S3): a person writes, with and without a
// file or the log, is answered, also while the app is closed, and deletes what they wrote. Who reads support is the policy's
// to say, and here it names nobody but us.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const supportDisclosure = "support:urnetwork"

func (self *supportEntry) fileByteCount() (byteCount int64) {
	for _, event := range self.Events {
		byteCount += event.ByteCount
	}
	return byteCount
}

// The notice before the first message (S3): the person puts it off, sees that nothing goes without it, and then says that
// they understand it. page is the open conversation, nil for ur.
func (self *App) readSupportNotice(page *View) {
	self.t.Helper()
	if self.Name == "ur" {
		later := []typed{{prompt: "Not now: ", answer: "not now"}}
		if shown, err := self.ur.enter(self.t.Context(), later, "disclosures", "ack", supportDisclosure); err == nil {
			self.t.Fatalf("ur took another answer for the person's: %s", shown)
		}
		self.UrAnswering([]typed{{prompt: "Not now: ", answer: "I understand"}}, "disclosures", "ack", supportDisclosure)
		return
	}
	shown := page.Await("the field", func(page Snapshot) bool {
		composer := page.Text("composer_id")
		return composer == "asks_first" || composer == "open" || composer == "closed" || composer == "no_notice"
	})
	if composer := shown.Text("composer_id"); composer != "asks_first" {
		self.t.Fatalf("%s asks for no yes to support's notice: %s %s", self.Name, composer, shown.Text("closed_reason_id"))
	}
	page.Act("CloseNotice")
	if shown = page.Await("the notice again", func(page Snapshot) bool { return page.Text("composer_id") == "asks_first" }); shown.Bool("can_send") {
		self.t.Fatalf("%s sends before the notice was understood: %s", self.Name, shown)
	}
	// numbers as the page has them
	version, revision, locale := int64(shown.Number("notice.text_version")), int64(shown.Number("notice.text_revision")), shown.Text("notice.locale")
	self.addPageKey()
	page.Act("OpenedNotice", version, revision, locale)
	page.Act("AcknowledgeNotice", version, revision, locale)
	page.Await("the open field", func(page Snapshot) bool { return page.Text("composer_id") == "open" })
}

// The person's message, once support has it.
func (self *App) writeToSupport(page *View, words string) supportEntry {
	self.t.Helper()
	if self.Name == "ur" {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "support", "send", words)
	} else {
		page.Act("SetDraft", words)
		page.Await("Send", func(page Snapshot) bool { return page.Bool("can_send") })
		page.Act("Send")
		defer func() {
			if self.t.Failed() {
				self.t.Logf("%s's conversation: %s", self.Name, page.Await("anything", func(Snapshot) bool { return true }))
			}
		}()
	}
	entry := self.world.awaitSupport(self.t, words, func(entries []supportEntry) bool { return len(entries) == 1 })[0]
	if page != nil {
		page.Await("the message in the conversation", func(page Snapshot) bool {
			return self.supportRow(page, "you", words) != nil && page.Text("draft") == ""
		})
	}
	return entry
}

func (self *App) supportRow(page Snapshot, sender string, words string) Snapshot {
	for _, row := range page.List("rows") {
		if row.Text("sender_id") == sender && row.Text("entry") != "" && strings.Contains(row.Text("text"), words) {
			return row
		}
	}
	return nil
}

func (self *App) awaitSupportAnswer(page *View, entry string, words string) {
	self.t.Helper()
	if page != nil {
		page.Await("the answer", func(page Snapshot) bool { return self.supportRow(page, "support", words) != nil })
		return
	}
	shown := ""
	for end := time.Now().Add(waitTimeout); time.Now().Before(end); time.Sleep(time.Second) {
		if shown = self.Ur("support", "show", entry); strings.Contains(shown, words) {
			return
		}
	}
	self.t.Fatalf("ur has no answer: %s", shown)
}

func (self *App) openSupport() *View {
	if self.Name == "ur" {
		return nil
	}
	return self.Open("Support")
}

// S1 and S3: the no first, then a message, its answer, and an answer that comes while the app is closed.
func TestJourneyWritesToSupport(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		page := app.openSupport()
		app.readSupportNotice(page)
		words := "My shop's code never came " + app.NetworkId
		if app.Name == "ur" {
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "support", "send", words)
		} else {
			page.Act("SetDraft", words)
			page.Await("Send", func(page Snapshot) bool { return page.Bool("can_send") })
			page.Act("SetDraft", "")
			page.Await("an empty field", func(page Snapshot) bool { return !page.Bool("can_send") })
		}
		if entries := app.world.supportEntries(t, words); len(entries) != 0 {
			t.Fatalf("%s sent %+v without the person's word", app.Name, entries)
		}
		entry := app.writeToSupport(page, words)
		app.world.answerSupport(t, entry.Id, "Which shop is it?")
		app.awaitSupportAnswer(page, entry.Id, "Which shop is it?")
		app.away(func() { app.world.answerSupport(t, entry.Id, "It is mended now.") })
		app.AwaitOnline()
		page = app.openSupport()
		app.awaitSupportAnswer(page, entry.Id, "Which shop is it?")
		app.awaitSupportAnswer(page, entry.Id, "It is mended now.")
	})
}

// A picture of one grey dot, as the smallest PNG there is.
const onePixel = "\x89\x50\x4e\x47\x0d\x0a\x1a\x0a\x00\x00\x00\x0d\x49\x48\x44\x52\x00\x00\x00\x01\x00\x00\x00\x01\x08\x00\x00\x00\x00\x3a\x7e\x9b\x55\x00\x00\x00\x0a\x49\x44\x41\x54\x78\xda\x63\xa8\x07\x00\x00\x81\x00\x80\x7e\x1c\x29\xc7\x00\x00\x00\x00\x49\x45\x4e\x44\xae\x42\x60\x82"

// S2: a screenshot of the person's goes with the message, and once they took it off again it doesn't.
func TestJourneySendsSupportAFile(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		page := app.openSupport()
		app.readSupportNotice(page)
		directory := filepath.Join(app.directory, "picked")
		path, content := filepath.Join(directory, "screenshot-1.png"), onePixel
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		without, with := "No picture with this "+app.NetworkId, "The picture shows it "+app.NetworkId
		if app.Name == "ur" {
			app.writeToSupport(nil, without)
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "support", "send", with, "--attach="+path)
		} else {
			attach := func() {
				page.Act("OpenAttach")
				if app.Name != "browser" {
					page.Act("SetFileRoot", directory)
				}
				page.Act("AddFile", filepath.Base(path), app.handOver(path))
				page.Await("the file", func(page Snapshot) bool {
					return len(page.List("selection.files")) == 1 && page.Bool("selection.files_checked") && !page.Bool("selection_busy")
				})
				page.Act("Attach")
				page.Await("the file on the message", func(page Snapshot) bool {
					return page.Number("attached.checked_count") == 1 && !page.Bool("attach_open")
				})
			}
			attach()
			page.Act("OpenAttach")
			page.Act("SetFilesChecked", false)
			page.Act("Attach")
			page.Await("no file on the message", func(page Snapshot) bool {
				return page.Number("attached.checked_count") == 0 && !page.Bool("attach_open")
			})
			app.writeToSupport(page, without)
			attach()
			app.writeToSupport(page, with)
		}
		app.world.awaitSupport(t, with, func(entries []supportEntry) bool {
			return len(entries) == 1 && entries[0].fileByteCount() == int64(len(content))
		})
		if entries := app.world.supportEntries(t, without); len(entries) != 1 || entries[0].fileByteCount() != 0 {
			t.Fatalf("%s sent a file that was taken off: %+v", app.Name, entries)
		}
	})
}

// S2: the log goes with the message only once the person ticked it, and they can read it whole before.
func TestJourneySendsSupportTheLog(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		page := app.openSupport()
		app.readSupportNotice(page)
		words := "The log is with this " + app.NetworkId
		if app.Name == "ur" {
			if shown := app.Ur("support", "logs"); !strings.Contains(shown, "support log bundle") {
				t.Fatalf("ur doesn't show the log it would send: %s", shown)
			}
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "support", "send", words, "--logs")
		} else {
			page.Act("OpenAttach")
			page.Act("ReadBundle")
			page.Await("the log to read", func(page Snapshot) bool { return page.Text("bundle.text") != "" })
			page.Act("SetBundleChecked", true)
			page.Await("the tick", func(page Snapshot) bool { return page.Bool("selection.bundle_checked") })
			page.Act("Attach")
			app.writeToSupport(page, words)
		}
		app.world.awaitSupport(t, words, func(entries []supportEntry) bool { return len(entries) == 1 && 0 < entries[0].fileByteCount() })
	})
}

// S1's Delete: the message goes at support, and the person's own record of it only once they ask for that too.
func TestJourneyDeletesAMessageToSupport(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		page := app.openSupport()
		app.readSupportNotice(page)
		words := "I shouldn't have written this " + app.NetworkId
		entry := app.writeToSupport(page, words)
		if app.Name == "ur" {
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "support", "delete", entry.Id)
			if len(app.world.supportEntries(t, words)) != 1 {
				t.Fatal("ur deleted the message on a no")
			}
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "support", "delete", entry.Id)
		} else {
			page.Act("Delete", entry.Id)
			page.Await("the question about the record", func(page Snapshot) bool {
				return page.Text("erasure.state_id") == "offered" && page.Text("erasure.entry") == entry.Id
			})
		}
		app.world.awaitSupport(t, words, func(entries []supportEntry) bool { return len(entries) == 0 })
		if app.Name == "ur" {
			if shown := app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "support", "erase", entry.Id); !strings.Contains(shown, "nothing changed") {
				t.Fatalf("ur erased its record on a no: %s", shown)
			}
			if shown := app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "support", "erase", entry.Id); !strings.Contains(shown, "is erased") {
				t.Fatalf("ur doesn't erase its record: %s", shown)
			}
			app.Restart()
			app.AwaitOnline()
			if shown, _ := app.ur.enter(t.Context(), nil, "support", "show", entry.Id); strings.Contains(shown, words) {
				t.Fatalf("ur still has the message: %s", shown)
			}
			return
		}
		page.Act("EraseRecord", entry.Id)
		page.Await("the record to be gone", func(page Snapshot) bool { return page.Text("erasure.state_id") == "done" })
		page.Act("CloseErasure")
		app.Restart()
		app.AwaitOnline()
		page = app.openSupport()
		page.Await("an empty conversation", func(page Snapshot) bool {
			return page.Text("read.state") == "empty" && len(page.List("rows")) == 0
		})
	})
}
