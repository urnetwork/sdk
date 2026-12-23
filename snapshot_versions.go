//go:build !sidecar_page

package sdk

// snapshot_versions.go -- the version a value the apps keep carries (CODESTYLE,
// SDK: snapshots exposed to the apps carry a Version that increases on every
// change).
//
// The equals a binding generates compares the exported fields alone
// (gomobile's Java equals), and a list has none, so two values that differ in
// a list alone are equal there. An app that keeps the value it holds when the
// next one is equal to it (Android's Compose state, Kotlin's state flows) then
// draws the earlier one. A value with a list carries its version, which
// differs whenever the rest does.

import (
	"bytes"
	"encoding/json"
	"sync"
)

// The versions of the values one producer builds: a later one each time the
// value built differs from the one built before it, the same one when it does
// not. A value is read whole as it is built, its lists' contents with it.
// Safe for concurrent use.
type snapshotVersions struct {
	lock    sync.Mutex
	last    []byte
	version int64
}

// The version of value, built with its own Version still 0.
func (self *snapshotVersions) of(value any) int64 {
	content, err := json.Marshal(value)
	self.lock.Lock()
	defer self.lock.Unlock()
	if err != nil || self.version == 0 || !bytes.Equal(content, self.last) {
		// a value that does not encode is a change each time
		self.version += 1
		self.last = content
	}
	return self.version
}
