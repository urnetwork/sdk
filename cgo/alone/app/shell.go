//go:build sidecar_alone

package main

// shell.go -- what follows the shell in the app: its Sidecar, and the pages that show only while the shell is open.

// A page that shows only while the shell is open: the compute balance under the transfer balance, wherever that is.
type shellPage interface{ SetOn(on bool) }

// The shell's line changed: it opened or closed, for whatever reason.
func (self *app) ShellChanged() {
	go self.followShell()
}

func (self *app) followShell() {
	self.followLock.Lock()
	defer self.followLock.Unlock()
	self.stateLock.Lock()
	shell, running := self.shell, self.running
	pages := []shellPage{}
	for _, view := range self.views {
		if page, ok := view.Interface().(shellPage); ok {
			pages = append(pages, page)
		}
	}
	self.stateLock.Unlock()
	if running == nil {
		return
	}
	open := shell.IsOpen()
	running.shellIs(open)
	for _, page := range pages {
		page.SetOn(open)
	}
}
