//go:build !ios_extension && js && !sidecar_page

// The shell on ur.io/app. A page has no local state: the line that remembers the last yes is in the page's own storage,
// which the page removes as it signs out. And a page can open at any address, so it asks whether the gate was answered.

package sdk

// The page's storage of one line, "" for none.
type SidecarShellKeep interface {
	Get() string
	Set(line string)
}

// Opens the shell over api, which it ends with, and remembers the last yes in keep. The page calls Start next.
func OpenSidecarShellViewControllerWithKeep(api *Api, keep SidecarShellKeep) *SidecarShellViewController {
	return newSidecarShellViewController(api.ctx, &sidecarShellApiSource{api: api, keep: &sidecarShellPageKeep{keep: keep}}, defaultSidecarViewSettings())
}

// Whether the snapshot is the answer for the sign-in held now: the server's, or the one remembered. A read that failed
// with none remembered settles as closed. The listeners hear it change.
func (self *SidecarShellViewController) IsSettled() bool {
	state := self.current()
	return state.signInId == self.source.signInId() && state.gate.settled
}

type sidecarShellPageKeep struct {
	keep SidecarShellKeep
}

// See sidecarShellKeep.
func (self *sidecarShellPageKeep) getSidecarAvailable(account string) bool {
	return account != "" && self.keep.Get() == account
}

// See sidecarShellKeep.
func (self *sidecarShellPageKeep) setSidecarAvailable(account string, available bool) error {
	line := ""
	if available {
		line = account
	}
	self.keep.Set(line)
	return nil
}
