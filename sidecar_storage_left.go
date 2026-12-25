//go:build !ios_extension

package sdk

// The repos that a move can't go on with once the device that did the moving is gone: their copies with our servers aren't
// whole, or are another Owner's own to open, and of keylessIds only that device had the keys. Immutable.
type sidecarStorageLeftRepos struct {
	repoIds    []*Id
	keylessIds []*Id
}

// Every repo that it names, which a second yes gives up. nil has none.
func (self *sidecarStorageLeftRepos) all() []*Id {
	if self == nil {
		return nil
	}
	return append(append([]*Id{}, self.repoIds...), self.keylessIds...)
}
