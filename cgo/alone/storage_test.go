//go:build sidecar_alone

package alone

// storage_test.go -- Settings > Storage: where the network's data is and how much of it (DESIGN-UI.md's ST3), and taking old
// versions of a file out of it for good (STORE-4).

import (
	"strings"
)

// Waits until the page says that the storage is at where, "island" for this device's own and "hosted" for ours, and holds at
// least byteCount.
func (self *App) AwaitStored(where string, byteCount int64) {
	self.t.Helper()
	if self.ur != nil {
		says := map[string]string{"island": "store: ", "hosted": "mode:       hosted"}[where]
		self.Until("saying where the data is", func() bool { return strings.Contains(self.Ur("storage", "status"), says) })
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await("where the data is", func(page Snapshot) bool {
		held := page.Number("hosted_byte_count")
		if where == "island" {
			held = page.Number("part.used_byte_count")
		}
		return page.Text("where.id") == where && page.Bool("where.holder_this") == (where == "island") && float64(byteCount) <= held
	})
}

// The page has no switch for a backup and says nothing of one: its snapshot names none, by which every app draws both.
func (self *App) SeesNoBackup() {
	self.t.Helper()
	if self.ur != nil {
		if said := self.Ur("storage", "status"); strings.Contains(strings.ToLower(said), "backup") {
			self.t.Fatalf("ur speaks of a backup: %s", said)
		}
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	shown := page.Await("what is stored", func(page Snapshot) bool { return page.Text("where.id") != "" })
	if backup, known := shown["backup"]; !known || backup != nil {
		self.t.Fatalf("the page speaks of a backup: %v, %t", backup, known)
	}
}
