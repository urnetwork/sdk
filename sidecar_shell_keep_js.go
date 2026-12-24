//go:build !ios_extension && js && !sidecar_page

// The shell on ur.io/app. A page has no local state: the line that remembers the last yes is in the page's own storage,
// which the page removes as it signs out.

package sdk

// The page's storage of one line, "" for none.
type SidecarShellKeep interface {
	Get() string
	Set(line string)
}

// Opens the shell over api, which it ends with, and remembers the last yes in keep. The page calls Start next.
func OpenSidecarShellViewControllerWithKeep(api *Api, keep SidecarShellKeep) *SidecarShellViewController {
	return newSidecarShellViewController(api.ctx, &sidecarShellApiSource{api: api, keep: &sidecarShellPageKeep{keep: keep}}, defaultSidecarShellSettings())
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
