//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// Builds of Go apps on ur.io (sidecar DESIGN-COMPUTE.md section 58, CO-193 and CO-194). The page Worker holds the member's
// keys and links nothing that builds, so the core's driver runs beside the compiler, in an engine of its own, as the
// program cmd/goappbuild of the sidecar module. It asks for all it needs by the import module ur.build, whose messages
// that program's own file lists, and this answers: with the source, with a run of the compiler or the linker in the other
// engine, with a module from Go's proxy, and with what an earlier build left.
//
// The driver reads source and modules that strangers wrote. It is given nothing of the member's but this source, and it can
// have nothing fetched but from Go's proxy, by the way out that the network's policy gives a web fetch.
//
// Phones compile this file for its tests alone.
package sdk

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The toolchain's Go release (goapp.ToolchainGoVersion, which this may not import; TestGoAppPageBuilderNames holds them
// together).
const goAppToolchainGoVersion = "go1.27.5"

// The one place that a build's downloads come from, and their limits, as on every other app (goapp.DefaultBuildSettings).
const (
	goAppModuleProxyUrl         = "https://proxy.golang.org/"
	goAppModuleMaxByteCount     = 64 * 1024 * 1024
	goAppModuleFetchTimeout     = 2 * time.Minute
	goAppModuleFetchMaxCount    = 4
	goAppModuleRedirectMaxCount = 5
)

// How long an answer of the browser's stands: the person can delete what it has of the toolchain, under Storage.
const goAppToolchainLookInterval = time.Minute

var goAppDriverAreas = map[string][]string{"ur.build": {"begin", "progress", "fetch", "tool", "kept", "keep", "end"}}

// The JSON head of a message of ur.build, either way: four bytes with its length come before it, and the bytes of files
// follow, in order.
type goAppBuildHead struct {
	Files []goAppBuildFile `json:"files,omitempty"`

	AddModules bool `json:"addModules,omitempty"`

	Phase      string `json:"phase,omitempty"`
	DoneCount  int64  `json:"doneCount,omitempty"`
	TotalCount int64  `json:"totalCount,omitempty"`

	Url          string `json:"url,omitempty"`
	MaxByteCount int64  `json:"maxByteCount,omitempty"`
	Missing      bool   `json:"missing,omitempty"`

	// of what a build keeps for the next one
	Name string `json:"name,omitempty"`

	Arguments []string `json:"arguments,omitempty"`
	Outputs   []string `json:"outputs,omitempty"`
	ExitCode  int      `json:"exitCode,omitempty"`

	GoVersion      string            `json:"goVersion,omitempty"`
	Modules        []string          `json:"modules,omitempty"`
	Faults         []goAppBuildFault `json:"faults,omitempty"`
	MissingModules []string          `json:"missingModules,omitempty"`

	Message string `json:"message,omitempty"`
}

type goAppBuildFile struct {
	Path string `json:"path,omitempty"`
	// a file of the toolchain
	Name      string `json:"name,omitempty"`
	ByteCount int    `json:"byteCount"`
	Missing   bool   `json:"missing,omitempty"`
}

// goapp.Diagnostic, as it is written in JSON.
type goAppBuildFault struct {
	File          string `json:"file"`
	InModule      bool   `json:"inModule"`
	Line          int64  `json:"line"`
	Column        int64  `json:"column"`
	Message       string `json:"message"`
	MissingImport string `json:"missingImport"`
}

func (self *goAppBuildHead) add(path string, content []byte, body []byte) []byte {
	self.Files = append(self.Files, goAppBuildFile{Path: path, ByteCount: len(content)})
	return append(body, content...)
}

func encodeGoAppBuildMessage(head *goAppBuildHead, body []byte) ([]byte, error) {
	headBytes, err := json.Marshal(head)
	if err != nil {
		return nil, err
	}
	message := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+len(headBytes)+len(body)), uint32(len(headBytes)))
	return append(append(message, headBytes...), body...), nil
}

// A message's head, its files in order, nil for one that isn't there, and the bytes after them.
func decodeGoAppBuildMessage(message []byte) (head *goAppBuildHead, contents [][]byte, rest []byte, err error) {
	errCutOff := errors.New("the driver's message is cut off")
	if len(message) < 4 || uint64(len(message)-4) < uint64(binary.LittleEndian.Uint32(message)) {
		return nil, nil, nil, errCutOff
	}
	headByteCount := int(binary.LittleEndian.Uint32(message))
	head = &goAppBuildHead{}
	if err := json.Unmarshal(message[4:4+headByteCount], head); err != nil {
		return nil, nil, nil, err
	}
	rest = message[4+headByteCount:]
	for _, file := range head.Files {
		if file.Missing || file.Name != "" {
			contents = append(contents, nil)
			continue
		}
		if file.ByteCount < 0 || len(rest) < file.ByteCount {
			return nil, nil, nil, errCutOff
		}
		contents = append(contents, rest[:file.ByteCount:file.ByteCount])
		rest = rest[file.ByteCount:]
	}
	return head, contents, rest, nil
}

type goAppPageBuilder struct {
	tools             *goAppTools
	openModuleSession func(ctx context.Context) (sidecar.FetchSession, error)
	// told when what GoAppToolchain answers has changed
	changed func()

	stateLock sync.Mutex
	// whether an engine is being asked how much is to be downloaded, and when one last answered
	looking  bool
	lookTime time.Time
}

func newGoAppPageBuilder(tools *goAppTools, openModuleSession func(ctx context.Context) (sidecar.FetchSession, error), changed func()) *goAppPageBuilder {
	return &goAppPageBuilder{tools: tools, openModuleSession: openModuleSession, changed: changed}
}

// See sidecar.GoAppBuilder. Only the page around an engine knows what the browser has of the toolchain, so a call asks it
// where the last answer is old, and says so once there is another. Nothing but the toolchain's list is fetched for it.
func (self *goAppPageBuilder) GoAppToolchain() (goVersion string, toolsByteCount int64) {
	if self.beginLook() {
		go self.look()
	}
	return goAppToolchainGoVersion, self.tools.toolsByteCount()
}

// See sidecar.GoAppBuilderLimit. GoAppToolchain's look finds it out.
func (self *goAppPageBuilder) GoAppCannotBuild() string {
	return self.tools.cannotBuild()
}

func (self *goAppPageBuilder) beginLook() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.looking || time.Since(self.lookTime) < goAppToolchainLookInterval {
		return false
	}
	self.looking = true
	return true
}

func (self *goAppPageBuilder) look() {
	ctx, cancel := context.WithTimeout(context.Background(), goAppModuleFetchTimeout)
	defer cancel()
	byteCount, cannotBuild := self.tools.toolsByteCount(), self.tools.cannotBuild()
	// what it says of the size comes before the list itself, which may fail: offline, perhaps, and the next call asks again
	_, _ = self.tools.readManifest(ctx)
	known := 0 <= self.tools.toolsByteCount() || self.tools.cannotBuild() != ""
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.looking = false
		if known {
			self.lookTime = time.Now()
		}
	}()
	if byteCount != self.tools.toolsByteCount() || cannotBuild != self.tools.cannotBuild() {
		self.changed()
	}
}

// See sidecar.GoAppBuilder.
func (self *goAppPageBuilder) BuildGoApp(ctx context.Context, run *sidecar.GoAppBuildRun) (*sidecar.GoAppBuilt, error) {
	_, release := self.tools.hold()
	defer release()
	progress := run.Progress
	if progress == nil {
		progress = func(*sidecar.GoAppBuildProgress) {}
	}
	// a browser may have lost what it had, or the person deleted it: no more comes than the page last said
	err := self.tools.use(func(engine *goAppWebEngine) error {
		return engine.loadTools(ctx, max(0, self.tools.toolsByteCount()), func(doneByteCount int64, byteCount int64) {
			progress(&sidecar.GoAppBuildProgress{Phase: sidecar.GoAppPhaseTools, DoneCount: doneByteCount, TotalCount: byteCount})
		})
	})
	if err != nil {
		return nil, err
	}
	manifest, err := self.tools.readManifest(ctx)
	if err != nil {
		return nil, err
	}
	source := &goAppBuildHead{AddModules: run.AddModules}
	sourceBytes := source.add("", manifest, nil)
	err = fs.WalkDir(run.Source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(run.Source, path)
		if err == nil {
			sourceBytes = source.add(path, content, sourceBytes)
		}
		return err
	})
	if err != nil {
		return nil, err
	}

	// whatever a call still does ends with the build
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	openSession := self.openModuleSession
	if run.Offline {
		openSession = func(ctx context.Context) (sidecar.FetchSession, error) {
			return nil, errors.New("this build may not download modules")
		}
	}
	fetcher := newGoAppModuleFetcher(ctx, openSession)
	defer fetcher.close()
	out := &goAppPageBuild{tools: self.tools, fetcher: fetcher, source: source, sourceBytes: sourceBytes, progress: progress}
	defer out.calls.Wait()
	defer cancel()

	driver := openGoAppWebEngine(self.tools.host, true)
	defer driver.close()
	ended, err := driver.runApp(ctx, &goAppRun{
		module: goAppDriverModule, args: []string{"go-build"}, areas: goAppDriverAreas,
		call: func(_ string, name string, request []byte, answer func(code int32, response []byte)) {
			if name == "fetch" || name == "tool" {
				out.calls.Go(func() { out.answer(ctx, name, request, answer) })
				return
			}
			// the rest takes no time, and the progress has an order
			out.answer(ctx, name, request, answer)
		},
	})
	if err != nil {
		return nil, err
	}
	return out.built(ended)
}

// One build that is out.
type goAppPageBuild struct {
	tools       *goAppTools
	fetcher     *goAppModuleFetcher
	source      *goAppBuildHead
	sourceBytes []byte
	progress    func(progress *sidecar.GoAppBuildProgress)
	calls       sync.WaitGroup

	stateLock sync.Mutex
	end       *goAppBuildHead
	contents  [][]byte
}

func (self *goAppPageBuild) answer(ctx context.Context, name string, request []byte, answer func(code int32, response []byte)) {
	head, body, err := self.answerOf(ctx, name, request)
	if err != nil {
		head, body = &goAppBuildHead{Message: err.Error()}, nil
	}
	response, err := encodeGoAppBuildMessage(head, body)
	if err != nil {
		answer(1, nil)
		return
	}
	answer(0, response)
}

func (self *goAppPageBuild) answerOf(ctx context.Context, name string, request []byte) (*goAppBuildHead, []byte, error) {
	head, contents, rest, err := decodeGoAppBuildMessage(request)
	if err != nil {
		return nil, nil, err
	}
	switch name {
	case "begin":
		return self.source, self.sourceBytes, nil
	case "progress":
		phase := sidecar.GoAppPhaseCompile
		if head.Phase == "modules" {
			phase = sidecar.GoAppPhaseModules
		}
		// the linker has no count, and the packages' stays at its end meanwhile
		if head.Phase != "link" {
			self.progress(&sidecar.GoAppBuildProgress{Phase: phase, DoneCount: head.DoneCount, TotalCount: head.TotalCount})
		}
		return &goAppBuildHead{}, nil, nil
	case "fetch":
		content, err := self.fetcher.fetch(ctx, head.Url, head.MaxByteCount)
		return &goAppBuildHead{Missing: err == nil && content == nil}, content, err
	case "tool":
		return self.runTool(ctx, head, contents)
	case "kept":
		content, ok := self.tools.kept.get(head.Name)
		return &goAppBuildHead{Missing: !ok}, content, nil
	case "keep":
		self.tools.kept.put(head.Name, rest)
		return &goAppBuildHead{}, nil, nil
	case "end":
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.end, self.contents = head, contents
		return &goAppBuildHead{}, nil, nil
	}
	return nil, nil, fmt.Errorf("the driver asked for %q", name)
}

func (self *goAppPageBuild) runTool(ctx context.Context, head *goAppBuildHead, contents [][]byte) (*goAppBuildHead, []byte, error) {
	tool := &goAppTool{module: goAppToolModule, args: append([]string{goAppToolName}, head.Arguments...)}
	for i, file := range head.Files {
		tool.files = append(tool.files, goAppToolFile{path: goAppEnginePath(file.Path), name: file.Name, content: contents[i]})
	}
	for _, path := range head.Outputs {
		tool.outputs = append(tool.outputs, goAppEnginePath(path))
	}
	result, err := self.tools.runTool(ctx, tool)
	if err != nil {
		return nil, nil, err
	}
	answer := &goAppBuildHead{ExitCode: result.exitCode}
	body := answer.add("", result.stdout, nil)
	body = answer.add("", result.stderr, body)
	for _, path := range head.Outputs {
		if output, ok := result.outputs[goAppEnginePath(path)]; ok {
			body = answer.add(path, output, body)
		} else {
			answer.Files = append(answer.Files, goAppBuildFile{Path: path, Missing: true})
		}
	}
	return answer, body, nil
}

// What the driver said at its end, once its program is over.
func (self *goAppPageBuild) built(ended *goAppEnd) (*sidecar.GoAppBuilt, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.end == nil {
		return nil, fmt.Errorf("the build's program %s: %s", ended.reason, cmp.Or(ended.message, ended.code, strconv.Itoa(ended.exitCode)))
	}
	switch {
	case 0 < len(self.end.Faults):
		faults := []*sidecar.GoAppFault{}
		for _, fault := range self.end.Faults {
			faults = append(faults, &sidecar.GoAppFault{
				Path: fault.File, InModule: fault.InModule, Line: fault.Line, Column: fault.Column, Message: fault.Message, MissingImport: fault.MissingImport,
			})
		}
		return nil, &sidecar.GoAppSourceError{Faults: faults}
	case 0 < len(self.end.MissingModules):
		return nil, &sidecar.GoAppModulesError{Modules: self.end.MissingModules, Cause: errors.New(self.end.Message)}
	case self.end.Message != "":
		return nil, errors.New(self.end.Message)
	case len(self.contents) == 0 || self.contents[0] == nil:
		return nil, errors.New("the build's program gave no file")
	}
	built := &sidecar.GoAppBuilt{File: self.contents[0], GoVersion: self.end.GoVersion, Modules: self.end.Modules, ChangedFiles: map[string][]byte{}}
	for i, content := range self.contents[1:] {
		built.ChangedFiles[self.end.Files[i+1].Path] = content
	}
	return built, nil
}

// One build's downloads. goapp.SessionModuleFetcher does the same for the apps that may link it. The session opens at the
// first download, and checks every address it is asked for. Safe for concurrent use.
type goAppModuleFetcher struct {
	ctx         context.Context
	cancel      context.CancelFunc
	openSession func(ctx context.Context) (sidecar.FetchSession, error)
	client      *http.Client

	stateLock sync.Mutex
	session   sidecar.FetchSession
	closed    bool
}

func newGoAppModuleFetcher(ctx context.Context, openSession func(ctx context.Context) (sidecar.FetchSession, error)) *goAppModuleFetcher {
	fetcherCtx, cancel := context.WithCancel(ctx)
	fetcher := &goAppModuleFetcher{ctx: fetcherCtx, cancel: cancel, openSession: openSession}
	fetcher.client = &http.Client{
		// a transport with a dial of its own never uses the browser's fetch
		Transport: &http.Transport{
			DialContext:         fetcher.dial,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxConnsPerHost:     goAppModuleFetchMaxCount,
			MaxIdleConnsPerHost: goAppModuleFetchMaxCount,
		},
		CheckRedirect: func(request *http.Request, previous []*http.Request) error {
			if request.URL.Scheme != "https" || goAppModuleRedirectMaxCount < len(previous) {
				return errors.New("redirected away from https, or too often")
			}
			return nil
		},
	}
	return fetcher
}

// net/http lets a dial go on when its request has ended, so it ends with the fetcher as well: close waits for a session
// that is still being opened.
func (self *goAppModuleFetcher) dial(ctx context.Context, _ string, address string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, err
	}
	session, err := self.sharedSession(ctx)
	if err != nil {
		return nil, err
	}
	addrs := []netip.Addr{}
	if addrs, err = session.Resolve(ctx, host); err == nil {
		var conn net.Conn
		if conn, err = session.DialPinned(ctx, host, uint16(port), addrs); err == nil {
			return conn, nil
		}
	}
	if ctx.Err() == nil {
		// an exit may have gone: the next download opens another session
		self.drop(session)
	}
	return nil, err
}

// The one session, opened by whoever dials first while the others wait.
func (self *goAppModuleFetcher) sharedSession(ctx context.Context) (sidecar.FetchSession, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, net.ErrClosed
	}
	if self.session == nil {
		session, err := self.openSession(ctx)
		if err != nil {
			return nil, err
		}
		self.session = session
	}
	return self.session, nil
}

func (self *goAppModuleFetcher) drop(session sidecar.FetchSession) {
	dropped := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.session != session {
			return false
		}
		self.session = nil
		return true
	}()
	if dropped {
		session.Close()
	}
}

// The body of url, or nil where the proxy has nothing there.
func (self *goAppModuleFetcher) fetch(ctx context.Context, url string, maxByteCount int64) ([]byte, error) {
	if !strings.HasPrefix(url, goAppModuleProxyUrl) {
		return nil, errors.New("a build's modules come from Go's proxy alone")
	}
	maxByteCount = min(maxByteCount, goAppModuleMaxByteCount)
	ctx, cancel := context.WithTimeout(ctx, goAppModuleFetchTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := self.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return nil, nil
	default:
		return nil, fmt.Errorf("%s answered %s", url, response.Status)
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, maxByteCount+1))
	if err != nil {
		return nil, err
	}
	if maxByteCount < int64(len(content)) {
		return nil, fmt.Errorf("%s is over %d bytes", url, maxByteCount)
	}
	return content, nil
}

func (self *goAppModuleFetcher) close() {
	self.cancel()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	self.client.CloseIdleConnections()
	if self.session != nil {
		self.session.Close()
		self.session = nil
	}
}
