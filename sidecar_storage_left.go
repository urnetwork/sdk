//go:build !ios_extension

package sdk

// What going on without the device that did the moving was refused for: the repos that can't be kept then, whose copies with
// our servers aren't whole, or are another Owner's own to open, and of keylessIds only that device had the keys. Or, while
// that can't be said yet, the other computers that may have those keys, and then no repo: no yes gives anything up before
// they were heard. Immutable.
type sidecarStorageLeftRepos struct {
	repoIds    []*Id
	keylessIds []*Id
	turnOn     []*SidecarStorageMoveTurnOnRow
}

// Every repo that it names, which a second yes gives up. nil has none.
func (self *sidecarStorageLeftRepos) all() []*Id {
	if self == nil {
		return nil
	}
	return append(append([]*Id{}, self.repoIds...), self.keylessIds...)
}

// The computer of key that has to be on. "" and 0 for a name and a time that nobody here knows.
func newSidecarStorageMoveTurnOnRow(key string, name string, phone bool, heardAtMillis int64) *SidecarStorageMoveTurnOnRow {
	return &SidecarStorageMoveTurnOnRow{Key: key, Name: sidecarShownName(name), Phone: phone, HeardAtMillis: heardAtMillis}
}
