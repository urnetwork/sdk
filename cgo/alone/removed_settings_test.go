//go:build sidecar_alone

package alone

// removed_settings_test.go -- what a device had set before it was removed (owner decisions 1125, 1135 and 1452;
// plan/PORTING-LOST-DEVICE.md A and B): the page "Settings to confirm", and ur settings. The setting of these journeys is the one
// where models may run: Europe alone.

import "strings"

const europeAlone = `{"allow":["EU/EEA"]}`

// The person has models stay in Europe.
func (self *App) KeepModelsInEurope() {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "models", "set", "--residency="+europeAlone)
		return
	}
	page := self.openToRead("ModelSettings")
	defer page.Close()
	page.Await("where models may run", func(page Snapshot) bool { return page.Bool("can_change") && page.Text("residency.rule") == "anywhere" })
	page.Act("SetResidencyRule", "allow")
	page.Await("the places", func(page Snapshot) bool {
		return page.Text("residency.rule") == "allow" && page.has("places", "EU/EEA")
	})
	page.Act("SetResidencyPlace", "EU/EEA", true)
	page.Await("Save", func(page Snapshot) bool {
		return page.Bool("can_save_residency") && page.has("residency.places", "EU/EEA")
	})
	page.Act("SaveResidency")
	page.Await("the choice saved", func(page Snapshot) bool {
		return page.Text("residency_saved.rule") == "allow" && !page.Bool("residency_changed") && page.Text("error_id") == ""
	})
}

// This app has the person's choice, whichever device they made it on. An open page doesn't follow what another device saves, so
// the person has it read again.
func (self *App) AwaitModelsInEurope() {
	self.t.Helper()
	if self.ur != nil {
		self.Until("models that stay in Europe", func() bool { return strings.Contains(self.Ur("models", "settings"), "Residency "+europeAlone) })
		return
	}
	page := self.openToRead("ModelSettings")
	defer page.Close()
	self.Until("models that stay in Europe", func() bool {
		now := page.Now()
		places := now.Texts("residency_saved.places")
		if now.Text("residency_saved.rule") == "allow" && len(places) == 1 && places[0] == "EU/EEA" {
			return true
		}
		page.Act("Refresh")
		return false
	})
}

// The setting waits for the person since the device is gone, and who had set it stands beside it. They leave it open at first,
// which changes nothing, and then say that it is theirs.
func (self *App) ConfirmModelsInEurope() {
	self.t.Helper()
	const name = "models.residency"
	if self.ur != nil {
		self.Until("a setting that waits", func() bool { return strings.Contains(self.Ur("settings"), name) })
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "settings", "confirm"); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur confirms settings on a no: %s", shown)
		}
		if shown := self.Ur("settings"); !strings.Contains(shown, name) {
			self.t.Fatalf("the setting waits no more after a no: %s", shown)
		}
		self.UrAnswering(self.signs(), "settings", "confirm")
		return
	}
	page := self.Open("SettingsToConfirm")
	defer page.Close()
	waits := page.Await("the setting that waits", func(page Snapshot) bool { return page.Row("settings", "setting.key", name) != nil })
	if row := waits.Row("settings", "setting.key", name); row.Text("setting.reason") != "written" || row.Text("choice") != "keep" || row.Text("setting.device_id") == "" {
		self.t.Errorf("%s doesn't say which device had set it, and that it holds: %s", self.Name, row)
	}
	page.Act("Choose", name, "")
	open := page.Await("the setting left open", func(page Snapshot) bool {
		row := page.Row("settings", "setting.key", name)
		return row != nil && row.Text("choice") == ""
	})
	if open.Number("chosen_count") != waits.Number("chosen_count")-1 {
		self.t.Errorf("%s would still confirm what the person left open: %s", self.Name, open)
	}
	page.Act("Choose", name, "keep")
	ready := page.Await("that it can be confirmed", func(page Snapshot) bool {
		return page.Bool("can_confirm") && page.Number("chosen_count") == waits.Number("chosen_count")
	})
	page.Act("Confirm", ready.Text("revision"))
	if end := page.Await("that it is the person's", func(page Snapshot) bool {
		return page.Text("failed_reason") != "" || !page.Bool("is_saving") && page.Row("settings", "setting.key", name) == nil
	}); end.Text("failed_reason") != "" {
		self.t.Fatalf("%s doesn't confirm a setting: %s", self.Name, end)
	}
}

// What the removed device had set was kept, so the limit it set waits for nobody. What waits is what every removal of the device
// that wrote last puts back at its strict value, also where nobody had changed it, and the person says yes to those.
func (self *App) ConfirmWhatTheRemovalReset() {
	self.t.Helper()
	const reset, kept = "approvals", "models.residency"
	if self.ur != nil {
		self.Until("having only the strict values to confirm", func() bool {
			shown := self.Ur("settings")
			return strings.Contains(shown, reset) && !strings.Contains(shown, kept)
		})
		self.UrAnswering(self.signs(), "settings", "confirm")
		return
	}
	page := self.Open("SettingsToConfirm")
	defer page.Close()
	waits := page.Await("only the strict values to confirm", func(page Snapshot) bool {
		return isRead(page) && page.Bool("can_confirm") && page.Row("settings", "setting.key", reset) != nil && page.Row("settings", "setting.key", kept) == nil
	})
	for _, row := range waits.List("settings") {
		if row.Text("setting.reason") != "reset" || row.Text("choice") != "keep" {
			self.t.Errorf("%s asks about a setting that was kept: %s", self.Name, row)
		}
	}
	page.Act("Confirm", waits.Text("revision"))
	if end := page.Await("that they are the person's", func(page Snapshot) bool {
		return page.Text("failed_reason") != "" || !page.Bool("is_saving") && len(page.List("settings")) == 0
	}); end.Text("failed_reason") != "" {
		self.t.Fatalf("%s doesn't confirm a setting: %s", self.Name, end)
	}
}

// No setting waits for the person.
func (self *App) AwaitNothingToConfirm() {
	self.t.Helper()
	if self.ur != nil {
		self.Until("no setting that waits", func() bool { return strings.Contains(self.Ur("settings"), "No setting waits for you.") })
		return
	}
	page := self.Open("SettingsToConfirm")
	defer page.Close()
	page.Await("no setting that waits", func(page Snapshot) bool { return isRead(page) && len(page.List("settings")) == 0 })
}
