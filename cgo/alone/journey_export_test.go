//go:build sidecar_alone

package alone

// journey_export_test.go -- journey B on the free plan, where this device holds the network's storage: the person exports it
// to a drive of theirs, loses the device, and restores the export on a new one with the 12 words. DESIGN.md §18.8's Islands
// row; DESIGN-UI.md's Export and "Restore from an export".

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestJourneyRestoresFromAnExport(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		words := app.SetUpWithCode()
		app.MakeRepository("recipes")
		export := app.NewExport()
		app.Export(export)
		// what came after it is in no export, and a second one into the same folder takes it in
		app.MakeRepository("letters")
		app.Restart()
		app.AwaitOnline()
		app.Export(export)
		app.Lose()

		back := app.Beside(app.kind)
		if back.ur != nil {
			back.takeAccount(app)
			urRestores(t, back, export, words)
		} else {
			back.SignIn(app)
			page := back.openRestore()
			page.CheckExport(export)
			found := page.Await("what the export says of itself", func(page Snapshot) bool {
				return page.at("export") != nil || page.Text("error_id") != ""
			})
			if found.Number("export.member_count") != 1 || !found.Bool("export.has_code") || len(found.List("export.devices")) != 1 {
				t.Fatalf("%s says of the export: %s", back.Name, found)
			}
			var taken bool
			if page.Read("Restore", &taken, strings.Join(append(slices.Clone(words[:11]), words[0]), " ")); taken {
				t.Errorf("%s takes words that are no code", back.Name)
			}

			// the drive comes out in the middle, and the restore goes on with it after a restart
			export.PullOut()
			if page.Read("Restore", &taken, strings.Join(words, " ")); !taken {
				t.Fatalf("%s doesn't take the words", back.Name)
			}
			stopped := page.Await("that it stopped", func(page Snapshot) bool { return page.Text("act_id") == "" && page.Text("error_id") != "" })
			if !slices.Contains([]string{"files", "folder", "retry"}, stopped.Text("error_id")) {
				t.Errorf("%s says of a drive that is gone: %s", back.Name, stopped)
			}
			page.Close()
			export.Return()
			back.requireNowhere(words)
			back.Restart()
			// its page stands in place of the set-up from now on
			back.awaitStanding("to go on with the restore", isRestoring)
			page = back.openRestorePage()
			page.CheckExport(export)
			page.Await("the same export", func(page Snapshot) bool { return page.at("export") != nil })
			if page.Read("Restore", &taken, strings.Join(words, " ")); !taken {
				t.Fatalf("%s doesn't take the words again", back.Name)
			}
			waiting := page.Await("that it is restored and waits", func(page Snapshot) bool {
				return page.Text("state_id") == "waiting" || page.Text("act_id") == "" && page.Text("error_id") != ""
			})
			if waiting.Text("state_id") != "waiting" || waiting.Number("admits_at_millis") == 0 {
				t.Fatalf("%s doesn't restore: %s", back.Name, waiting)
			}
			page.Close()
			back.requireNowhere(words)

			back.AfterDays(recoveryDays)
			page = back.Open("StorageRestore")
			page.Await("that the words are asked for again", func(page Snapshot) bool { return page.Text("state_id") == "admitted" })
			if page.Read("GoOn", &taken, strings.Join(words, " ")); !taken {
				t.Fatalf("%s doesn't take the words after the wait", back.Name)
			}
		}
		back.AwaitOnline()
		back.AwaitRepository("recipes")
		back.AwaitRepository("letters")
		back.requireNowhere(words)
		back.Restart()
		back.AwaitOnline()
		back.AwaitRepository("letters")
		// the storage is this device's now, with all that a device of its own does
		back.MakeRepository("plans")
	})
}

// The paid month is over and the storage came home, in the days in which our servers still have their old copy. The export was
// made while a device that the person had lost before still asked to be let in with the same words: it could ask only while the
// storage was with us, since without a plan each device begins with a storage of its own. Whoever has it could be let in by the
// restored log, so the restore ends with "Create a new code", and until then the storage serves this device alone (decision 1421).
// The log also names the device that had the storage, which is signed out before anything else is removed (1641).
func TestJourneyRestoresWithAnotherAttemptOpen(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Compute)
		words := app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.AwaitStored("hosted", 1)
		asks := app.Beside(app.kind)
		asks.SignIn(app)
		asks.AwaitWaiting()
		if asks.ur != nil {
			if shown := asks.urRecover(words); !strings.Contains(shown, "recovery filed") {
				t.Fatalf("ur doesn't take the code: %s", shown)
			}
		} else {
			page := asks.openWaiting()
			page.Await("that a code can be entered", func(page Snapshot) bool { return page.Bool("can_enter_code") })
			page.EnterWords(words)
			page.Await("that the code was taken", func(page Snapshot) bool {
				return slices.Contains([]string{"counts", "counts_by_holder"}, page.Text("code_id"))
			})
			page.Close()
		}
		asks.Lose()
		app.PlanRunsOut()
		app.BringStorageHome()
		app.AwaitStoredHere(1)
		export := app.NewExport()
		app.Export(export)
		lost := app.siteDevices()
		app.Lose()

		back := app.Beside(app.kind)
		if back.ur != nil {
			back.takeAccount(app)
			back.UrRestore(export, words)
			back.AfterDays(recoveryDays)
			removed := false
			back.Until("asked for new words", func() bool {
				shown, _ := back.ur.enter(t.Context(), urWords(words), "storage", "restore")
				if !removed && strings.Contains(shown, "haven't said that your lost devices are signed out") {
					// a computer that came in by a key signs no other device out, so the person does it on our site, as ur says
					back.removeSiteDevices(lost)
					removed = true
				}
				return strings.Contains(shown, "keychain recovery-rotate")
			})
		} else {
			back.SignIn(app)
			page := back.openRestore()
			page.CheckExport(export)
			page.Await("what the export says of itself", func(page Snapshot) bool { return page.at("export") != nil })
			var taken bool
			if page.Read("Restore", &taken, strings.Join(words, " ")); !taken {
				t.Fatalf("%s doesn't take the words", back.Name)
			}
			page.Await("that it is restored and waits", func(page Snapshot) bool { return page.Text("state_id") == "waiting" })
			page.Close()
			back.AfterDays(recoveryDays)
			page = back.Open("StorageRestore")
			page.Await("that the words are asked for again", func(page Snapshot) bool { return page.Text("state_id") == "admitted" })
			page.Read("GoOn", &taken, strings.Join(words, " "))
			page.Await("that new words are needed", func(page Snapshot) bool { return page.Text("state_id") == "new_code" })
			page.Close()
			// and it says so again after a restart
			back.Restart()
			page = back.Open("StorageRestore")
			page.Await("that new words are needed", func(page Snapshot) bool { return page.Text("state_id") == "new_code" })
			page.Close()
		}
		again := back.CreateCode()
		if strings.Join(again, " ") == strings.Join(words, " ") {
			t.Errorf("%s gives the same words again", back.Name)
		}
		if back.ur == nil {
			page := back.Open("StorageRestore")
			page.Await("that nothing is left to do", func(page Snapshot) bool { return page.Text("state_id") == "none" })
			page.Close()
		}
		back.AwaitOnline()
		back.AwaitRepository("recipes")
	})
}

// The page of the restore, on a device that signed in and found no network within reach.
func (self *App) openRestore() *View {
	self.t.Helper()
	self.awaitSetUpDue()
	return self.openRestorePage()
}

// A restore has begun here, and needs its words again (SidecarWaitingRestoreWords).
func isRestoring(standing Snapshot) bool {
	return standing.Text("state_id") == "waiting" && standing.Text("reason_id") == "restore_words"
}

func (self *App) openRestorePage() *View {
	self.t.Helper()
	page := self.Open("StorageRestore")
	page.Await("that an export can be picked", func(page Snapshot) bool {
		return page.Text("act_id") == "" && slices.Contains([]string{"ready", "stopped"}, page.Text("state_id"))
	})
	return page
}

// The network's devices, as our site lists them to the person's own sign-in.
func (self *App) siteDevices() (clientIds []string) {
	self.t.Helper()
	listed := struct {
		Clients []struct {
			ClientId string `json:"client_id"`
		} `json:"clients"`
	}{}
	self.siteCall(http.MethodGet, "/network/clients", self.siteSignIn(), nil, &listed)
	for _, client := range listed.Clients {
		clientIds = append(clientIds, client.ClientId)
	}
	if len(clientIds) == 0 {
		self.t.Fatal("our site lists no device of the network")
	}
	return clientIds
}

// The person removes devices there that they don't have any more.
func (self *App) removeSiteDevices(clientIds []string) {
	self.t.Helper()
	credential := self.siteSignIn()
	for _, clientId := range clientIds {
		answer := struct {
			Error any `json:"error"`
		}{}
		self.site("/network/remove-client", credential, map[string]any{"client_id": clientId}, &answer)
		if answer.Error != nil {
			self.t.Fatalf("our site doesn't remove the device %s: %v", clientId, answer.Error)
		}
	}
}

func (self *App) takeAccount(made *App) {
	self.NetworkId, self.Address, self.password = made.NetworkId, made.Address, made.password
}

func urWords(words []string) []typed {
	return []typed{{prompt: "recovery code (12 words): ", answer: strings.Join(words, " "), optional: true}, {prompt: "[y/N] ", answer: "n", optional: true}}
}

// ur storage restore of an export on a computer that isn't signed in yet, up to the wait.
func (self *App) UrRestore(export *Export, words []string) {
	self.t.Helper()
	yes := typed{prompt: "Those above lose their access [y/N] ", answer: "y"}
	shown := self.UrSigningIn(append([]typed{yes}, urWords(words)...), "storage", "restore", export.path)
	if !strings.Contains(shown, "Devices in this export:") {
		self.t.Fatalf("ur doesn't say what the export holds: %s", shown)
	}
}

func urRestores(t *testing.T, back *App, export *Export, words []string) {
	// the drive comes out while ur asks, and the restore goes on with it after a restart
	pulls := typed{prompt: "Those above lose their access", answer: "y", does: func(shown string) bool {
		asks := strings.Contains(shown, "Those above lose their access [y/N] ")
		if asks {
			export.PullOut()
		}
		return asks
	}}
	shown, err := back.UrTrySigningIn(append([]typed{pulls}, urWords(words)...), "storage", "restore", export.path)
	switch {
	case err == nil:
		t.Errorf("ur restores from a drive that is gone: %s", shown)
	case !strings.Contains(shown, "Those above lose their access [y/N] "):
		t.Fatalf("ur storage restore never asks whether the others lose their access: %v: %s", err, shown)
	}
	export.Return()
	back.Restart()
	yes := typed{prompt: "Those above lose their access [y/N] ", answer: "y"}
	if shown := back.UrAnswering(append([]typed{yes}, urWords(words)...), "storage", "restore", export.path); !strings.Contains(shown, "restored and waiting") {
		t.Fatalf("ur doesn't go on with the restore: %s", shown)
	}
	back.requireNowhere(words)
	back.Restart()
	back.AfterDays(recoveryDays)
	back.Until("let in", func() bool {
		back.ur.enter(t.Context(), urWords(words), "storage", "restore")
		status, err := back.ur.status(t.Context())
		return err == nil && len(status.Networks) == 1 && status.Networks[0].State == "online"
	})
}
