//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_go_apps_source_core.go -- the core's Go apps (its go_apps.go;
// DESIGN-COMPUTE.md §58), as their screens ask for them.
//
// What the core cannot say yet, and what the screens show for it:
//
//	a hole in a Go version      nobody tells the core of one, so none is shown
//	enclaves                    every place is a device

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/urnetwork/sidecar"
)

// The core's Go apps: *sidecar.GoApps, or those of the daemon that has the core
// (sidecar_go_apps_source_daemon.go).
type sidecarGoAppsCore interface {
	List(ctx context.Context) ([]*sidecar.GoApp, error)
	Follow(changed func(key string, logOnly bool)) func()
	Resolve(ctx context.Context, address string) (string, error)
	Page(ctx context.Context, key string) (*sidecar.GoAppPage, error)
	LogPage(ctx context.Context, args *sidecar.GoAppLogArgs) (*sidecar.GoAppLogPage, error)
	New(ctx context.Context, name string) (string, error)
	Build(ctx context.Context, key string, addModules bool, agent *sidecar.GoAppAgentRun) error
	CancelBuild(ctx context.Context, key string) error
	PrepareBuild(ctx context.Context, key string) error
	CompilerKeptByteCount(ctx context.Context) (int64, error)
	RemoveCompilerKept(ctx context.Context) error
	Review(ctx context.Context, key string) (*sidecar.GoAppReview, error)
	Run(ctx context.Context, key string, digest string, permissionKeys []string) error
	Answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecar.GoAppAnswer) error
	Stop(ctx context.Context, key string, deviceId *sidecar.Id) error
	Needed(ctx context.Context, key string, deviceId *sidecar.Id) error
	Withdraw(ctx context.Context, key string, permissionKey string) error
	SetDayBudget(ctx context.Context, key string, nanoUsd int64) error
	Places(ctx context.Context, key string) (*sidecar.GoAppPlaces, error)
	RunOn(ctx context.Context, key string, deviceId sidecar.Id, digest string, permissionKeys []string, check sidecar.SidecarPresenceCheck) error
}

type sidecarGoAppsCoreSource struct {
	sidecarViewMember
	core sidecarGoAppsCore
	// the person's check, which a publish on another device may need; nil for a
	// device that has none
	check sidecar.SidecarPresenceCheck
}

func newSidecarGoAppsSource(owner *Sidecar, api *Api) sidecarGoAppsSource {
	member := newSidecarViewMember(owner, api)
	if owner.hidesGoApps() {
		return sidecarGoAppsNoSource{sidecarViewMember: member}
	}
	core, _ := owner.viewBackends()
	if core == nil {
		if daemon := newSidecarGoAppsDaemon(owner); daemon != nil {
			return &sidecarGoAppsCoreSource{sidecarViewMember: member, core: daemon}
		}
		return sidecarGoAppsNoSource{sidecarViewMember: member}
	}
	goApps, err := core.GoApps()
	if err != nil {
		return sidecarGoAppsNoSource{sidecarViewMember: member}
	}
	return &sidecarGoAppsCoreSource{sidecarViewMember: member, core: goApps, check: sidecarGoAppsCheckOf(owner)}
}

// Why the core did not answer, as a screen tells it apart.
func sidecarGoAppsReadErrorOf(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrGoAppUnavailable):
		// the person's vault is not open on this device
		return &sidecarReadError{state: SidecarReadLocked}
	case errors.Is(err, sidecar.ErrGoAppUnknown), errors.Is(err, sidecar.ErrGoAppLogAway):
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	return sidecarGoAppsActErrorOf(err)
}

// Why the core did not do it.
func sidecarGoAppsActErrorOf(err error) error {
	var refusal *sidecar.GoAppRefusal
	switch {
	case errors.As(err, &refusal):
		return &sidecarGoAppRefusal{id: refusal.Id, text: refusal.Text}
	case sidecarSaveKeyReason(err) != "":
		return &sidecarGoAppRefusal{id: sidecarSaveKeyReason(err)}
	case errors.Is(err, sidecar.ErrGoAppNoEngine):
		return errSidecarViewNotBuilt()
	case errors.Is(err, sidecar.ErrGoAppUnknown):
		return &sidecarGoAppRefusal{id: SidecarGoAppErrorGone}
	}
	return err
}

// The device an act or a read names, nil for "".
func sidecarGoAppDeviceIdOf(deviceId string) (*sidecar.Id, error) {
	if deviceId == "" {
		return nil, nil
	}
	id, err := sidecar.ParseId(deviceId)
	if err != nil {
		return nil, &sidecarGoAppRefusal{id: SidecarGoAppErrorGone}
	}
	return &id, nil
}

func (self *sidecarGoAppsCoreSource) apps(ctx context.Context) ([]*sidecarGoApp, error) {
	apps, err := self.core.List(ctx)
	if err != nil {
		return nil, sidecarGoAppsReadErrorOf(err)
	}
	shown := make([]*sidecarGoApp, 0, len(apps))
	for _, app := range apps {
		shown = append(shown, sidecarGoAppOf(app))
	}
	return shown, nil
}

func (self *sidecarGoAppsCoreSource) makeApp(ctx context.Context, name string) (string, error) {
	key, err := self.core.New(ctx, name)
	return key, sidecarGoAppsActErrorOf(err)
}

func (self *sidecarGoAppsCoreSource) follow(changed func(key string, logOnly bool)) Sub {
	return newSub(self.core.Follow(changed))
}

func (self *sidecarGoAppsCoreSource) page(ctx context.Context, key string) (*sidecarGoAppPage, error) {
	key, err := self.core.Resolve(ctx, key)
	if err != nil {
		return nil, sidecarGoAppsReadErrorOf(err)
	}
	page, err := self.core.Page(ctx, key)
	if err != nil {
		return nil, sidecarGoAppsReadErrorOf(err)
	}
	return sidecarGoAppPageOf(page), nil
}

// The most lines asked of the core at once on the way to older ones.
const sidecarGoAppLogReadCount = 512

// The core reads a log from its end. Toward newer lines this reads back from the
// newest until it is at the line asked from.
func (self *sidecarGoAppsCoreSource) logPage(ctx context.Context, key string, deviceId string, search string, request *sidecarPageRequest[SidecarGoAppLogRow]) (*sidecarPage[SidecarGoAppLogRow], error) {
	device, err := sidecarGoAppDeviceIdOf(deviceId)
	if err != nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	// when a device that can't be reached left what was read, 0 for the log as it is
	asOfMillis := int64(0)
	read := func(before uint64, limit int) ([]*sidecar.GoAppLogLine, bool, error) {
		page, err := self.core.LogPage(ctx, &sidecar.GoAppLogArgs{Key: key, DeviceId: device, Search: search, BeforeSeq: before, Limit: limit})
		if err != nil {
			return nil, false, sidecarGoAppsReadErrorOf(err)
		}
		asOfMillis = page.AsOfMillis
		return page.Lines, page.More, nil
	}
	from := uint64(0)
	if request.from != nil {
		from = uint64(request.from.Number)
	}
	if request.older {
		before := from
		if request.from != nil && request.inclusive {
			before += 1
		}
		lines, more, err := read(before, request.rowCount)
		if err != nil {
			return nil, err
		}
		return &sidecarPage[SidecarGoAppLogRow]{rows: sidecarGoAppLogRowsOf(lines), more: more, facts: asOfMillis}, nil
	}
	first := from + 1
	if request.from == nil || request.inclusive {
		first = from
	}
	// the lines from first on, the oldest first, as far as they are read
	newer := []*sidecar.GoAppLogLine{}
	for before := uint64(0); ; before = newer[0].Seq {
		lines, more, err := read(before, sidecarGoAppLogReadCount)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(lines, func(line *sidecar.GoAppLogLine) bool { return first <= line.Seq })
		if i < 0 {
			break
		}
		newer = append(slices.Clone(lines[i:]), newer...)
		// of what was read, only the oldest can be wanted
		wanted := request.rowCount + 1
		newer = newer[:min(len(newer), wanted)]
		if 0 < i || !more {
			break
		}
	}
	return &sidecarPage[SidecarGoAppLogRow]{
		rows: sidecarGoAppLogRowsOf(newer[:min(len(newer), request.rowCount)]),
		more: request.rowCount < len(newer), facts: asOfMillis,
	}, nil
}

func (self *sidecarGoAppsCoreSource) build(ctx context.Context, key string, addModules bool) error {
	return sidecarGoAppsActErrorOf(self.core.Build(ctx, key, addModules, nil))
}

func (self *sidecarGoAppsCoreSource) cancelBuild(ctx context.Context, key string) error {
	return sidecarGoAppsActErrorOf(self.core.CancelBuild(ctx, key))
}

func (self *sidecarGoAppsCoreSource) prepare(ctx context.Context, key string) error {
	return sidecarGoAppsActErrorOf(self.core.PrepareBuild(ctx, key))
}

func (self *sidecarGoAppsCoreSource) compilerKept(ctx context.Context) (int64, error) {
	byteCount, err := self.core.CompilerKeptByteCount(ctx)
	return byteCount, sidecarGoAppsReadErrorOf(err)
}

func (self *sidecarGoAppsCoreSource) removeCompilerKept(ctx context.Context) error {
	return sidecarGoAppsActErrorOf(self.core.RemoveCompilerKept(ctx))
}

func (self *sidecarGoAppsCoreSource) review(ctx context.Context, key string) (*sidecarGoAppReview, error) {
	review, err := self.core.Review(ctx, key)
	if err != nil {
		return nil, sidecarGoAppsActErrorOf(err)
	}
	return sidecarGoAppReviewOf(review), nil
}

func (self *sidecarGoAppsCoreSource) run(ctx context.Context, key string, digest string, permissionKeys []string) error {
	return sidecarGoAppsActErrorOf(self.core.Run(ctx, key, digest, permissionKeys))
}

func (self *sidecarGoAppsCoreSource) answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecarGoAppAnswer) error {
	return sidecarGoAppsActErrorOf(self.core.Answer(sidecar.WithPersonStart(ctx, sidecar.SidecarActionPublish), key, questionKey, digest, &sidecar.GoAppAnswer{
		Access: answer.accessId, Audience: answer.audienceId, DurationMillis: answer.durationMillis,
	}))
}

func (self *sidecarGoAppsCoreSource) stop(ctx context.Context, key string, deviceId string) error {
	device, err := sidecarGoAppDeviceIdOf(deviceId)
	if err != nil {
		return err
	}
	return sidecarGoAppsActErrorOf(self.core.Stop(ctx, key, device))
}

func (self *sidecarGoAppsCoreSource) keep(ctx context.Context, key string, deviceId string) error {
	device, err := sidecarGoAppDeviceIdOf(deviceId)
	if err != nil {
		return err
	}
	return sidecarGoAppsActErrorOf(self.core.Needed(ctx, key, device))
}

func (self *sidecarGoAppsCoreSource) withdraw(ctx context.Context, key string, permissionKey string) error {
	return sidecarGoAppsActErrorOf(self.core.Withdraw(ctx, key, permissionKey))
}

func (self *sidecarGoAppsCoreSource) setDayBudget(ctx context.Context, key string, nanoUsd int64) error {
	return sidecarGoAppsActErrorOf(self.core.SetDayBudget(ctx, key, nanoUsd))
}

func (self *sidecarGoAppsCoreSource) places(ctx context.Context, key string) (*sidecarGoAppPlaces, error) {
	places, err := self.core.Places(ctx, key)
	if err != nil {
		return nil, sidecarGoAppsActErrorOf(err)
	}
	return sidecarGoAppPlacesOf(places), nil
}

func (self *sidecarGoAppsCoreSource) runOn(ctx context.Context, key string, deviceId string, digest string, permissionKeys []string) error {
	device, err := sidecarGoAppDeviceIdOf(deviceId)
	if err != nil {
		return err
	}
	if device == nil {
		return &sidecarGoAppRefusal{id: SidecarGoAppErrorGone}
	}
	return sidecarGoAppsActErrorOf(self.core.RunOn(ctx, key, *device, digest, permissionKeys, self.check))
}

func sidecarGoAppOf(app *sidecar.GoApp) *sidecarGoApp {
	shown := &sidecarGoApp{key: app.Key, name: app.Name, folder: sidecarGoAppAddressOf(app, ""), agentName: app.AgentName, building: app.Building}
	if file := app.File; file != nil {
		shown.file = &sidecarGoAppFile{
			sha256: file.Sha256, byteCount: file.ByteCount, goVersion: file.GoVersion, builtAtMillis: file.BuiltAtMillis,
			areas: file.Areas, isOlderGo: file.OlderGo,
		}
	}
	for _, run := range app.Runs {
		shown.runs = append(shown.runs, sidecarGoAppRunOf(run))
	}
	for _, question := range app.Questions {
		here := slices.ContainsFunc(app.Runs, func(run *sidecar.GoAppRunView) bool { return run.ThisDevice && run.DeviceId == question.DeviceId })
		shown.questions = append(shown.questions, sidecarGoAppQuestionOf(question, here))
	}
	return shown
}

// The address the file editor opens a file of a Go app's folder by, and its
// folder's for path "". "" where the repo is not on this device: it opens nothing.
func sidecarGoAppAddressOf(app *sidecar.GoApp, path string) string {
	if app.Address == "" || path == "" {
		return app.Address
	}
	return app.Address + "/" + path
}

func sidecarGoAppRunOf(run *sidecar.GoAppRunView) *sidecarGoAppRun {
	shown := &sidecarGoAppRun{
		deviceId: run.DeviceId.String(), deviceName: run.DeviceName, placeId: SidecarGoAppPlaceDevice, thisDevice: run.ThisDevice,
		online: run.ThisDevice || run.Online, stateId: run.State, errorText: run.ErrorText, fileSha256: run.FileSha256,
		startedAtMillis: run.StartedAtMillis, endedAtMillis: run.EndedAtMillis, seenAtMillis: run.SeenAtMillis,
		idle: run.Idle, endsWithApp: run.EndsWithApp, slow: run.Slow,
	}
	for _, name := range run.Names {
		shown.names = append(shown.names, &sidecarGoAppName{host: name.Host, url: name.Url, audienceId: name.Audience, expiresAtMillis: name.ExpiresMillis})
	}
	return shown
}

func sidecarGoAppQuestionOf(question *sidecar.GoAppQuestion, thisDevice bool) *sidecarGoAppQuestion {
	shown := &sidecarGoAppQuestion{
		key: question.Key, digest: question.Digest, kindId: question.Kind,
		deviceId: question.DeviceId.String(), deviceName: question.DeviceName, thisDevice: thisDevice,
		area: question.Area, thing: question.Thing, accessIds: question.Accesses,
		host: question.Host, audienceIds: question.Audiences, durationMillis: question.DurationMillis,
		longestDurationMillis: question.LongestMillis, endsWithApp: question.EndsWithApp,
	}
	if question.ApprovalId != nil {
		shown.approvalId = question.ApprovalId.String()
	}
	return shown
}

func sidecarGoAppPageOf(page *sidecar.GoAppPage) *sidecarGoAppPage {
	shown := &sidecarGoAppPage{
		app: sidecarGoAppOf(page.App), permissions: sidecarGoAppPermissionsOf(page.Permissions),
		dayBudgetNanoUsd: page.DayBudgetNanoUsd, spentTodayNanoUsd: page.SpentTodayNanoUsd, hasMoreActs: page.MoreActs,
		dataHere: page.DataHere, canMoveData: page.CanMoveData,
		inPage: page.InPage, publishRefused: page.PublishRefused, publisherNames: page.PublisherNames,
	}
	for _, file := range page.Source {
		shown.files = append(shown.files, &sidecarGoAppSource{path: file.Path, address: sidecarGoAppAddressOf(page.App, file.Path), byteCount: file.ByteCount})
	}
	if build := page.Build; build != nil {
		shown.build = &sidecarGoAppBuild{
			phaseId: build.Phase, doneCount: build.DoneCount, totalCount: build.TotalCount, toolsByteCount: build.ToolsByteCount, toolsOutsideStore: build.ToolsOutsideStore, cannotBuildId: build.CannotBuild,
			missingModules: build.MissingModules, errorText: build.ErrorText, toolsErrorId: build.ToolsError, sourceMoved: build.SourceMoved,
		}
		for _, fault := range build.Faults {
			row := &sidecarGoAppFault{path: fault.Path, line: fault.Line, column: fault.Column, message: fault.Message, missingImport: fault.MissingImport}
			if fault.Path != "" && !fault.InModule {
				row.address = sidecarGoAppAddressOf(page.App, fault.Path)
			}
			shown.build.faults = append(shown.build.faults, row)
		}
	}
	for _, act := range page.Acts {
		shown.acts = append(shown.acts, &sidecarGoAppAct{key: act.Key, atMillis: act.AtMillis, area: act.Area, call: act.Call, thing: act.Thing, outcomeId: act.Outcome})
	}
	return shown
}

func sidecarGoAppPermissionsOf(permissions []*sidecar.GoAppPermission) []*sidecarGoAppPermission {
	shown := []*sidecarGoAppPermission{}
	for _, permission := range permissions {
		row := &sidecarGoAppPermission{key: permission.Key, area: permission.Area, thing: permission.Name, accessId: permission.Access, expiresAtMillis: permission.ExpiresMillis}
		if deviceId := permission.DeviceId; deviceId != nil {
			// "" says all of the person's devices, so one with no name shows its id
			row.deviceName = cmp.Or(permission.DeviceName, deviceId.String())
		}
		shown = append(shown, row)
	}
	return shown
}

func sidecarGoAppReviewOf(review *sidecar.GoAppReview) *sidecarGoAppReview {
	shown := &sidecarGoAppReview{
		digest: review.Digest, seen: review.Seen, areas: review.Areas, rebuilt: review.Rebuilt,
		permissions: sidecarGoAppPermissionsOf(review.Permissions),
	}
	for _, change := range review.Changes {
		shown.changes = append(shown.changes, &sidecarGoAppChange{path: change.Path, kindId: change.Kind, before: change.Before, after: change.After})
	}
	return shown
}

func sidecarGoAppPlacesOf(places *sidecar.GoAppPlaces) *sidecarGoAppPlaces {
	shown := &sidecarGoAppPlaces{digest: places.Digest}
	if places.Review != nil {
		shown.review = sidecarGoAppReviewOf(places.Review)
	}
	for _, place := range places.Places {
		shown.places = append(shown.places, &sidecarGoAppPlace{
			deviceId: place.DeviceId.String(), deviceName: place.DeviceName, placeId: SidecarGoAppPlaceDevice, online: place.Online, running: place.Running,
		})
	}
	for _, name := range places.Names {
		shown.hosts = append(shown.hosts, name.Host)
	}
	return shown
}

func sidecarGoAppLogRowsOf(lines []*sidecar.GoAppLogLine) []*SidecarGoAppLogRow {
	rows := make([]*SidecarGoAppLogRow, 0, len(lines))
	for _, line := range lines {
		row := &SidecarGoAppLogRow{Key: strconv.FormatUint(line.Seq, 10), Number: int64(line.Seq), AtMillis: line.AtMillis, StreamId: SidecarGoAppLogOut, Text: line.Text}
		if line.App {
			row.StreamId = SidecarGoAppLogApp
		}
		rows = append(rows, row)
	}
	return rows
}
