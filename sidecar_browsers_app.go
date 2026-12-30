//go:build !js && !android && !sidecar_http && !ios_extension && (!ios || macos) && (!sdk_mobile_bind || macos || (darwin && !ios))

package sdk

// sidecar_browsers_app.go -- a Mac app that holds the logins itself serves the web
// browsers of its computer itself (sidecar's nativehost/app.go): on a Mac with the app
// and no ur, URnetwork's extension reaches the app through the app's own program. It is
// built wherever the core has the unlock, so that its tests run on every computer.

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/nativehost"
)

// The browsers that this app serves: one desk for the app's life, over every Sidecar
// that it opens after another.
type sidecarAppBrowserDesk struct {
	desk *sidecar.MailBrowserDesk

	stateLock sync.Mutex
	host      *SidecarAppHost
	serving   bool
}

var sidecarAppBrowsers = sync.OnceValue(func() *sidecarAppBrowserDesk {
	self := &sidecarAppBrowserDesk{}
	self.desk = sidecar.NewMailBrowserDesk(&sidecar.MailBrowserDeskArgs{
		Networks: self.networks,
		Ask: func(ctx context.Context, prompt *sidecar.PersonUnlockPrompt) error {
			return sidecarAppUnlockDesk().Ask(ctx, prompt)
		},
		Use: self.use,
	})
	return self
})

func (self *sidecarAppBrowserDesk) served() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.serving
}

// The core that the app has open, nil for none.
func (self *sidecarAppBrowserDesk) local() *sidecar.Sidecar {
	host := func() *SidecarAppHost {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.host
	}()
	if host == nil {
		return nil
	}
	var owner *Sidecar
	host.askRole(func(role sidecarAppRole) bool {
		owner = role.sidecar()
		return owner != nil
	})
	if owner == nil {
		return nil
	}
	local, _ := owner.backends()
	return local
}

func (self *sidecarAppBrowserDesk) networks() []*sidecar.MailBrowserNetwork {
	if local := self.local(); local != nil {
		if network := sidecar.MailBrowserNetworkOf(local); network != nil {
			return []*sidecar.MailBrowserNetwork{network}
		}
	}
	return nil
}

func (self *sidecarAppBrowserDesk) use(ctx context.Context) {
	if local := self.local(); local != nil {
		ctx, cancel := context.WithTimeout(ctx, sidecarUseTimeout)
		defer cancel()
		// one that stays shut is told as locked
		local.Use(ctx)
	}
}

// Serves the web browsers of this computer from now until the app ends, in folder: the
// container of the app group that the app shares with its own programs. The Mac app
// calls it once, after SetPersonUnlock. The result says why nothing is served.
func (self *SidecarAppHost) ServeBrowsers(folder string) *SidecarResult {
	browsers := sidecarAppBrowsers()
	browsers.stateLock.Lock()
	browsers.host = self
	started := browsers.serving
	browsers.serving = true
	browsers.stateLock.Unlock()
	if started {
		return sidecarResultOf("", nil)
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		browsers.stateLock.Lock()
		browsers.serving = false
		browsers.stateLock.Unlock()
		return sidecarResultOf("", errors.New("the browsers need a folder that is there"))
	}
	go connect.HandleError(func() {
		if err := nativehost.ServeApp(self.ctx, &nativehost.AppServeArgs{Desk: browsers.desk, Folder: folder}); err != nil {
			browsers.stateLock.Lock()
			browsers.serving = false
			browsers.stateLock.Unlock()
		}
	})
	return sidecarResultOf("", nil)
}

// What a browser on this Mac reads to find the app's program.
type SidecarBrowserManifest struct {
	// the browser, as the person reads it
	Name string `json:"name"`
	// the browser's own folder, and the manifest's path in it, both under the home folder.
	// A Mac without the folder doesn't have the browser
	Folder string `json:"folder"`
	Path   string `json:"path"`
	// what the file holds
	Content string `json:"content"`
}

type SidecarBrowserManifestList struct {
	exportedList[*SidecarBrowserManifest]
}

func NewSidecarBrowserManifestList() *SidecarBrowserManifestList {
	return &SidecarBrowserManifestList{exportedList: *newExportedList[*SidecarBrowserManifest]()}
}

// The manifests that let each browser on this Mac start program, the app's own by its
// whole path, for URnetwork's extension and for no other. The app writes each at its
// start where the browser's folder is there. Empty for a path that is not whole.
func SidecarBrowserManifests(program string) *SidecarBrowserManifestList {
	manifests := NewSidecarBrowserManifestList()
	ids, err := nativehost.PublishedIds()
	if err != nil || len(program) == 0 || program[0] != '/' {
		return manifests
	}
	for _, browser := range nativehost.MacBrowsers() {
		content, err := nativehost.Manifest(ids, program, browser.Firefox)
		if err != nil {
			continue
		}
		manifests.Add(&SidecarBrowserManifest{Name: browser.Name, Folder: browser.Folder, Path: browser.ManifestPath(), Content: string(content)})
	}
	return manifests
}

// RunSidecarNativeHost for the Mac app, which runs no daemon: folder is ServeBrowsers'.
func RunSidecarNativeHostIn(arguments *StringList, folder string, app SidecarNativeHostApp) int {
	if arguments == nil {
		return 1
	}
	args := &nativehost.AppHostArgs{Arguments: arguments.getAll(), Stdin: os.Stdin, Stdout: os.Stdout, Folder: folder}
	if app != nil {
		args.OpenApp = func() error { return sidecarNativeHostOpen(app) }
	}
	if err := nativehost.RunAppHost(context.Background(), args); err != nil {
		return 1
	}
	return 0
}

// The browsers that this app serves itself, nil where ur daemon does or nothing does.
func sidecarAppBrowsersOf(owner *Sidecar) sidecarBrowsersHolder {
	browsers := sidecarAppBrowsers()
	if local, _ := owner.backends(); local == nil || !browsers.served() {
		return nil
	}
	return browsers
}

// err as the page shows it.
func sidecarAppUnlockRefusalOf(err error) error {
	var refusal *sidecar.PersonUnlockRefusal
	if !errors.As(err, &refusal) {
		return err
	}
	id, ok := sidecarUnlockIds[string(refusal.Reason)]
	if !ok {
		id = SidecarUnlockFailed
	}
	return &sidecarReadError{id: id, cause: err}
}

// See sidecarBrowsersHolder.
func (self *sidecarAppBrowserDesk) act(ctx context.Context, act string, id string) (*sidecarBrowsersRead, error) {
	networks := self.networks()
	if len(networks) == 0 {
		return nil, errSidecarMailUnavailable
	}
	networkId := networks[0].Id
	var err error
	switch act {
	case SidecarBrowserActAllow:
		err = self.desk.Allow(ctx, networkId, id, nil)
	case SidecarBrowserActRefuse:
		self.desk.Refuse(id)
	case SidecarBrowserActRemove:
		err = self.desk.Remove(networkId, id)
	}
	if err != nil {
		return nil, sidecarAppUnlockRefusalOf(err)
	}
	reply, err := self.desk.Browsers(networkId)
	if err != nil {
		return nil, err
	}
	rows := func(browsers []*sidecar.DaemonMailBrowser) []*SidecarBrowser {
		rows := []*SidecarBrowser{}
		for _, browser := range browsers {
			rows = append(rows, &SidecarBrowser{
				Id: browser.Id, Name: browser.Name, PairedMillis: browser.PairedMs, UsedMillis: browser.UsedMs, Code: browser.Code, UntilMillis: browser.UntilMs,
			})
		}
		return rows
	}
	return &sidecarBrowsersRead{browsers: rows(reply.Browsers), waiting: rows(reply.Waiting)}, nil
}
