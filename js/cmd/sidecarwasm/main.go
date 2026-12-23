//go:build js && wasm && (sidecar_http || sidecar_page)

// The page Worker's main, sidecar.wasm (§18.10, D-SDK-19): the sidecar on the browser's leg, which the key origin
// https://sidecar.ur.io/v1/ runs as a Worker for ur.io's pages (§18.8).
//
// It builds on two legs (owner decision 794). On the sidecar_http leg, which ur.io's page Worker serves until M13a and
// the extension's Worker keeps after it, it links the sidecar root and protocol and this module's sidecarworker, which
// names no sdk or connect package: a connect-only js/wasm main is already 55.0 MB unstripped, since Go links every
// imported package's init, connect's IP stack included. The module requires both, and sdk/dependency_boundary_test.go's
// leg for this main fails on any connect, gVisor, sdk, net/rpc or template package in its closure. On the sidecar_page
// leg, ur.io's page Worker's from M13a (DESIGN-COMPUTE §7.5, D-HARN-15), it links the apps' leg of the root with its
// compute families and the full connect client, the server engines' hosts left out, under the gate sidecar's make size
// holds (check/size_page_test.go). The leg's own files say what differs (leg_http_js.go, leg_page_js.go), and each part
// a leg adds to an opened network registers from its own file (components_js.go), so main.go is the same on both.
//
// Build the sidecar_http leg unstripped with make build_sidecar_wasm:
//
//	CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -tags sidecar_http -trimpath -o wasm/sidecar.wasm ./cmd/sidecarwasm
//
// and the sidecar_page leg stripped, as its gate reads it, with make build_sidecar_page_wasm, -tags sidecar_page and
// -ldflags "-s -w" into wasm/sidecar_page.wasm. The loader serves only what its signed sums name, so the page leg's
// build ships only once a release names it (M13a).
//
// The main is a thin shell (SDK-M4-04): it opens one network's state, from that network's own IndexedDB database,
// urnetwork-sidecar-v1-<network_id> (store_indexeddb.go), its store and its WebCrypto root key, an instance on them and
// this leg's sidecar.Sidecar, with no host component and no TokenSource, so §5.6's sidecarTokenManager refreshes over
// POST /sidecar/bind, GET /auth/refresh with the ClientKey's DPoP proof and the token exchange for evs and gkm
// (§18.10's leg row), and then starts the parts its leg registers. It runs no HeadCheck and raises no unwitnessed
// (plan-SDK-small-readings #8). Everything a page asks goes to sidecarworker, whose seams this file fills: the Sidecar,
// an EvsClient of this leg built at the first read, and the Sidecar's record reader. It never listens.
//
// The same member replica as the native SDK checks config bases, group keys and EVS pushes. Views
// become available once this browser's own read-only admission and authorization are published.
//
// worker.js opens the network only while it holds the network's Web Lock, urnetwork-sidecar-<network_id> (SDK-M4-05),
// so one Worker a network ever loads its keychain, token and MLS state, and, each network being its own database and
// instance, that lock covers everything the Worker writes (owner decision 217). The lock is named by the id worker.js
// was given, so open takes a network id only in its canonical text: a Worker under a lock that names the id another
// way could open the same database beside its holder.

package main

import (
	"context"
	"errors"
	"net/url"
	"sync"

	"github.com/urnetwork/sidecar"
	_ "github.com/urnetwork/sidecar/protocol"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The global the loader reads once the program has started: the release version, empty in a development build, and
// the Worker's calls (bridge_js.go). Set before main first blocks, so it is there when the loader's go.run returns.
const sidecarWasmGlobalName = "urnetworkSidecar"

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	holdPageHeap(defaultPageHeapSettings())
	publishPageWorker(newPageWorker(ctx))
	// the Worker lives as long as its page: nothing here returns, so later callbacks find Go running
	select {}
}

// What open takes from worker.js: the network this Worker serves, and the environment's service urls, §18.9's table's
// where absent. worker.js reads them from the frame's staged config, never from a page.
type pageOpenConfig struct {
	NetworkId string           `json:"network_id"`
	Urls      *pageServiceUrls `json:"urls,omitempty"`
	// The promoted loader enables member actions only for a protected page origin.
	MemberDevice bool `json:"member_device,omitempty"`
	// A quick burner (§18.8, SDK-M8-14): memory only, on newBurnerInstance, with no Web Lock and no IndexedDB, its
	// close capability handed to the frame's document alone (keystore_memory.go).
	Burner bool `json:"burner,omitempty"`
}

// An environment's service urls.
type pageServiceUrls struct {
	Api      string `json:"api"`
	Auth     string `json:"auth"`
	Evs      string `json:"evs"`
	Gkm      string `json:"gkm"`
	Sockets  string `json:"sockets"`
	Dns      string `json:"dns"`
	Platform string `json:"platform"`
	// The compute broker's, https://<host>[:port] with no path, which the staged config names where the environment's
	// host list names one (mmm's stage.mjs); empty for none, every remote model then unavailable on the page.
	Compute string `json:"compute,omitempty"`
}

// What open answers: the opened network's state, ids as strings.
type pageStatusView struct {
	NetworkId    string `json:"network_id"`
	SidecarId    string `json:"sidecar_id,omitempty"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	MemberDevice bool   `json:"member_device,omitempty"`
	// The parts this leg added to the network, each running or unavailable (components_js.go); none on the
	// sidecar_http leg.
	Components []*pageComponentView `json:"components,omitempty"`
}

// The page Worker: at most one opened network. Safe for concurrent use.
type pageWorker struct {
	ctx context.Context
	// what a network's database is named under, before its id: indexedDbNamePrefix, or a test's own
	databaseNamePrefix string

	stateLock sync.Mutex
	opened    *pageNetwork
}

// A page Worker that opens nothing until worker.js asks.
func newPageWorker(ctx context.Context) *pageWorker {
	return &pageWorker{ctx: ctx, databaseNamePrefix: indexedDbNamePrefix}
}

// One opened network: its instance, its Sidecar and the Worker over them.
type pageNetwork struct {
	ctx          context.Context
	ephemeral    bool
	memberDevice bool
	networkId    sidecar.Id
	settings     *sidecar.SidecarSettings
	instance     *sidecar.SidecarInstance
	local        *sidecar.Sidecar
	// local's SidecarHost; nil for a quick burner's
	host       *pageHost
	worker     *sidecarworker.Worker
	supportLog *pageSupportLog
	tlsGroup   *sidecarworker.TlsGroupGate
	unlockOnce sync.Once
	// a quick burner's, which answers in place of worker; nil for a page Worker
	burner *sidecarworker.QuickBurner
	// the parts the leg registers, started once the network opened; for a quick burner, those that name it alone
	components []*pageComponentEntry

	replicaLock sync.Mutex
	replica     *sidecar.MemberReplica
	approvals   *sidecar.PageApprovalChannel
	closed      bool
	cardsConfig *sidecar.ConfigClient
	cardsEvs    *sidecar.EvsClient
}

// Checks the browser's TLS group before creating or reopening the network's
// keychain. An unread answer leaves it locked for the next operation to retry.
func (self *pageNetwork) Ready(ctx context.Context) error {
	if self.tlsGroup != nil {
		if err := self.tlsGroup.Ready(ctx); err != nil {
			return err
		}
	}
	self.unlockOnce.Do(self.unlock)
	return nil
}

// Reports the fixed refusal after a service negotiates an older group.
func (self *pageNetwork) Weak() bool {
	return self.tlsGroup != nil && self.tlsGroup.Weak()
}

// The opened network, or nil.
func (self *pageWorker) current() *pageNetwork {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.opened
}

// Opens config's network, or answers the one already open: the network's own IndexedDB database, its WebCrypto root
// key, an instance on them and this leg's Sidecar, unlocked by the key store's wrap as an app's is at start. A network
// the instance holds no record of opens unenrolled. Another network than the one open is refused, since a Worker
// serves one (§18.8's instance row). The id must be a network's, in its canonical text, the spelling worker.js names
// the network's lock by, and the database's name is built from the parsed id, never from the string given.
func (self *pageWorker) open(config *pageOpenConfig) (*pageStatusView, error) {
	networkId, err := sidecar.ParseId(config.NetworkId)
	if err != nil || networkId == (sidecar.Id{}) || config.NetworkId != networkId.String() {
		return nil, errors.New("open needs the network's id")
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.opened != nil {
		if self.opened.networkId != networkId {
			return nil, errors.New("this Worker serves another network")
		}
		return self.opened.status(), nil
	}
	settings := newPageSettings()
	if err := applyPageServiceUrls(settings, config.Urls); err != nil {
		return nil, err
	}
	memberDevice := config.MemberDevice && !config.Burner && pageLegName == "sidecar_page"
	if config.Burner {
		if err := configurePageBurnerComponents(pageComponentRegistrations, settings); err != nil {
			return nil, err
		}
	} else if err := configurePageComponents(pageComponentRegistrations, settings, memberDevice); err != nil {
		return nil, err
	}
	// §18.4's browsers row: the page Worker keeps 128 MiB of search cache in its own store, the burner its buckets in
	// memory (SDK-M10-04)
	if config.Burner {
		sidecarworker.DefaultQuickBurnerSearchSettings().Apply(settings)
	} else {
		sidecarworker.DefaultPageSearchSettings().Apply(settings)
	}
	if config.Burner {
		network, err := self.openBurner(networkId, settings)
		if err != nil {
			return nil, err
		}
		self.opened = network
		return network.status(), nil
	}
	database, err := openIndexedDb(indexedDbNetworkName(self.databaseNamePrefix, networkId))
	if err != nil {
		return nil, err
	}
	keyStore := newWebCryptoKeyStore(database)
	instance, err := newPageInstance(self.ctx, database, keyStore)
	if err != nil {
		return nil, err
	}
	var hostNetworkId *sidecar.Id
	for _, record := range instance.Networks() {
		if record.NetworkId == networkId {
			hostNetworkId = &networkId
		}
	}
	supportLog := newPageSupportLog(settings, memberDevice)
	host := &pageHost{instance: instance, networkId: hostNetworkId, keyStore: keyStore}
	local, tlsGroup, err := newPageSidecar(self.ctx, host, settings)
	if err != nil {
		supportLog.Close()
		instance.Close()
		return nil, err
	}
	network := &pageNetwork{
		ctx:          self.ctx,
		networkId:    networkId,
		memberDevice: memberDevice,
		settings:     settings,
		instance:     instance,
		local:        local,
		host:         host,
		supportLog:   supportLog,
		tlsGroup:     tlsGroup,
	}
	workerSettings := sidecarworker.DefaultWorkerSettings()
	workerSettings.DirectoryViewCoalesce = settings.Directory.ViewCoalesce
	var pageApprovals func() (*sidecar.PageApprovalChannel, error)
	if network.memberDevice {
		pageApprovals = network.pageApprovals
	}
	worker, err := sidecarworker.NewWorker(&sidecarworker.WorkerArgs{
		Sidecar:        local,
		Enroll:         network.enroll,
		Admission:      network.admission,
		PageApprovals:  pageApprovals,
		Repo:           network.repo,
		Records:        network.records,
		RecordReadable: network.recordReadable,
		Directory:      network.directory,
		Config:         network.config,
		Search:         network.search,
		Drops:          network.drops,
		Yield:          yieldToEventLoop,
		SignedOut:      network.signedOut,
		TlsGroup:       network,
		Settings:       workerSettings,
	})
	if err != nil {
		local.Close()
		supportLog.Close()
		instance.Close()
		return nil, err
	}
	network.worker = worker
	// A refused probe leaves the shell available to report the reason or retry.
	network.Ready(self.ctx)
	network.components = startPageComponents(pageComponentRegistrations, network)
	self.opened = network
	return network.status(), nil
}

// Answers requestJson with its reply's JSON: a part's where its registration names the operation
// (components_js.go), else the Worker's, or unavailable before open.
func (self *pageWorker) handle(ctx context.Context, requestJson []byte) []byte {
	network := self.current()
	if network == nil {
		return pageNotOpenReply(ctx, requestJson)
	}
	if network.burner != nil {
		return network.burner.HandleJson(ctx, requestJson)
	}
	if reply, ok := handlePageComponentRequest(ctx, network.components, pageComponentRegistrations, requestJson); ok {
		return reply
	}
	return network.worker.HandleJson(ctx, requestJson)
}

// Reports the frame's conditions (loader.js's browserConditions) to the opened network's search; nothing before open.
func (self *pageWorker) conditions(conditions *sidecarworker.WorkerConditions) {
	network := self.current()
	if network == nil {
		return
	}
	if network.burner != nil {
		network.burner.SetConditions(conditions)
		return
	}
	network.worker.SetConditions(conditions)
}

// Ends the opened network's Sidecar and closes its instance once the Sidecar's run loop has ended.
func (self *pageWorker) close(ctx context.Context) error {
	network := func() *pageNetwork {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		network := self.opened
		self.opened = nil
		return network
	}()
	if network == nil {
		return nil
	}
	// Join an unlock already in progress and prevent a pending probe from
	// reopening the keychain after the instance closes.
	network.unlockOnce.Do(func() {})
	closePageComponents(network.components)
	network.closeReplica()
	err := network.local.CloseAndWait(ctx)
	network.instance.Close()
	return err
}

// The reply to a request before open, the same checks as an open Worker's: an operation that reaches no seam answers
// as it would, and one that would read answers unavailable.
func pageNotOpenReply(ctx context.Context, requestJson []byte) []byte {
	worker, err := sidecarworker.NewWorker(&sidecarworker.WorkerArgs{
		Sidecar: pageUnopenedSidecar{},
		Repo: func(sidecar.Id) (sidecarworker.WorkerRepo, error) {
			return nil, sidecar.ErrSidecarClosed
		},
		Records: func() (sidecarworker.WorkerRecords, error) {
			return nil, sidecar.ErrSidecarClosed
		},
	})
	if err != nil {
		return []byte(`{"id":"","ok":false,"code":"failed"}`)
	}
	return worker.HandleJson(ctx, requestJson)
}

// The sidecar of a Worker not yet open: nothing enrolled, and a sign-out that refuses, since nothing is open to sign
// out of.
type pageUnopenedSidecar struct{}

// None.
func (self pageUnopenedSidecar) Identity() *sidecar.SidecarIdentity {
	return nil
}

// Locked, as a Sidecar is before its instance opens.
func (self pageUnopenedSidecar) Status() sidecar.SidecarStatus {
	return sidecar.SidecarStatus{State: sidecar.SidecarStateLocked}
}

// Refuses.
func (self pageUnopenedSidecar) Logout(ctx context.Context) error {
	return sidecar.ErrSidecarClosed
}

// The network's state now.
func (self *pageNetwork) status() *pageStatusView {
	status := self.local.Status()
	view := &pageStatusView{
		NetworkId:    self.networkId.String(),
		State:        string(status.State),
		Reason:       string(status.Reason),
		MemberDevice: self.memberDevice,
		Components:   pageComponentViews(self.components),
	}
	if identity := self.local.Identity(); identity != nil {
		view.SidecarId = identity.SidecarId.String()
	}
	return view
}

// repoId's verified reader, on the network's EvsClient.
func (self *pageNetwork) repo(repoId sidecar.Id) (sidecarworker.WorkerRepo, error) {
	client, err := self.evsClient()
	if err != nil {
		return nil, err
	}
	return client.Repo(repoId), nil
}

// repoId's drops, for the console's drop_states (SDK-M10-05): its reads on the network's EvsClient, which fail closed
// as every read here does until this leg's config verification fills the client.
func (self *pageNetwork) drops(repoId sidecar.Id) (sidecarworker.WorkerDrops, error) {
	client, err := self.evsClient()
	if err != nil {
		return nil, err
	}
	return client.Repo(repoId), nil
}

// The Sidecar's search (§5.4), whose calls answer unavailable until a host installs its engine: on this leg nothing does
// yet, since its sync, scope and key sources are the core's composition (SEARCH-M10-26's deferral).
func (self *pageNetwork) search() (sidecarworker.WorkerSearch, error) {
	return self.local, nil
}

// Whether text is an https origin with no user, path, query or fragment, as the compute client takes a base.
func pageBaseUrl(text string) bool {
	parsed, err := url.Parse(text)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil && parsed.Path == "" &&
		parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == ""
}

// settings' service urls: urls where given, whole, else §18.9's table's, the compute broker's where it names one.
func applyPageServiceUrls(settings *sidecar.SidecarSettings, urls *pageServiceUrls) error {
	if urls == nil {
		list, err := sidecar.SidecarHostListV1()
		if err != nil {
			return err
		}
		if err := list.ApplyServiceUrls(settings); err != nil {
			return err
		}
		applyPageComputeUrl(settings, list.ComputeUrl())
		return nil
	}
	for _, serviceUrl := range []string{urls.Api, urls.Auth, urls.Evs, urls.Gkm, urls.Sockets, urls.Dns} {
		if serviceUrl == "" {
			return errors.New("an environment's urls name every service")
		}
	}
	if urls.Compute != "" && !pageBaseUrl(urls.Compute) {
		return errors.New("an environment's compute url is an https origin")
	}
	applyPageComputeUrl(settings, urls.Compute)
	settings.ApiUrl = urls.Api
	settings.AuthUrl = urls.Auth
	settings.EvsUrl = urls.Evs
	settings.GkmUrl = urls.Gkm
	settings.SocketsUrl = urls.Sockets
	settings.DnsUrl = urls.Dns
	settings.PlatformUrl = urls.Platform
	return nil
}

// Successful sign-out has wiped the enrollment. Stop any credential
// flows immediately, even if the frame retains the open Worker.
func (self *pageNetwork) signedOut() {
	for _, entry := range self.components {
		if callback, ok := entry.component.(interface{ SignedOut() }); ok {
			callback.SignedOut()
		}
	}
	self.closeReplica()
}
