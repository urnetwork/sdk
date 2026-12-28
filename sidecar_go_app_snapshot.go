//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_app_snapshot.go -- the snapshot of one Go app's pages, made of the
// controller's state (sidecar_go_app_view_controller.go): what each page shows,
// and what may be pressed.

import (
	"slices"
)

func (self *SidecarGoAppViewController) GetSnapshot() *SidecarGoAppSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, the faults as what changed since the version the app holds.
func (self *SidecarGoAppViewController) GetSnapshotSince(version int64) *SidecarGoAppSnapshot {
	state, nowVersion, held := self.since(version)
	snapshot := &SidecarGoAppSnapshot{
		Version:          nowVersion,
		Read:             state.read.snapshot(),
		Runs:             NewSidecarGoAppRunList(),
		Addresses:        NewSidecarGoAppAddressList(),
		OtherNames:       NewStringList(),
		PublisherNames:   NewStringList(),
		Build:            &SidecarGoAppBuild{MissingImports: NewStringList(), MissingModules: NewStringList()},
		Sources:          NewSidecarGoAppSourceList(),
		Questions:        NewSidecarGoAppQuestionList(),
		Permissions:      NewSidecarGoAppPermissionList(),
		Acts:             NewSidecarGoAppActList(),
		MakingId:         state.makingId,
		MakingKey:        state.makingKey,
		Stopping:         state.stopping,
		StartingDeviceId: state.startingDeviceId,
		FailedId:         state.failedId,
		ErrorId:          state.errorId,
		ErrorText:        state.errorText,
	}
	var heldFaults *sidecarWindow[SidecarGoAppFault]
	if held != nil {
		heldFaults = &held.faults
	}
	snapshot.Faults = state.faultsSnapshot(heldFaults)
	page := state.actable()
	if page == nil {
		return snapshot
	}
	app := page.app
	snapshot.Key = app.key
	snapshot.Name = sidecarViewLine(app.name)
	snapshot.Folder = app.folder
	snapshot.AgentName = sidecarViewLine(app.agentName)
	snapshot.StateId, snapshot.SinceMillis = app.state()

	endsHere := false
	for _, run := range app.runs {
		if !run.running() {
			continue
		}
		if run.thisDevice {
			endsHere = run.endsWithApp
		} else if run.online {
			snapshot.OtherNames.Add(sidecarViewLine(run.deviceName))
		}
	}
	snapshot.GoesOnWithout = endsHere && 0 < snapshot.OtherNames.Len()
	snapshot.DataHere = snapshot.GoesOnWithout && page.dataHere
	for _, run := range app.runs {
		snapshot.Runs.Add(run.snapshot())
	}
	for _, name := range app.names() {
		snapshot.Addresses.Add(&SidecarGoAppAddress{
			Host: sidecarViewLine(name.host), Url: name.url, AudienceId: name.audienceId,
			Strangers: sidecarGoAppStrangers(name.audienceId), ExpiresAtMillis: name.expiresAtMillis,
		})
	}
	snapshot.PublishRefused = page.inPage && page.publishRefused
	for _, name := range page.publisherNames {
		snapshot.PublisherNames.Add(sidecarViewLine(name))
	}

	if run := app.logRun(); run != nil && !run.thisDevice {
		snapshot.LogDeviceId, snapshot.LogDeviceName = run.deviceId, sidecarViewLine(run.deviceName)
	}

	active := app.isActive()
	free := state.makingId == ""
	snapshot.CanBuild = free && page.canBuild()
	snapshot.CanCancelBuild = free && (page.building() || page.preparing())
	snapshot.CanRun = free && page.canRun()
	snapshot.CanStop = !state.stopping && active
	snapshot.CanRunOn = free && state.startingDeviceId == "" && app.file != nil
	snapshot.RunsHere = page.runsHere()
	snapshot.PrimaryId, snapshot.BuildPrimaryId = page.primaries()

	if build := page.build; build != nil {
		snapshot.Build.PhaseId = build.phaseId
		snapshot.Build.DoneCount, snapshot.Build.TotalCount = build.doneCount, build.totalCount
		snapshot.Build.Preparing = page.preparing()
		snapshot.Build.ToolsByteCount = max(0, build.toolsByteCount)
		snapshot.Build.ToolsOutsideStore = build.toolsOutsideStore && 0 < build.toolsByteCount
		snapshot.Build.AsksTools = state.asksTools()
		snapshot.Build.CannotBuildId = build.cannotBuildId
		snapshot.Build.Faulty = 0 < len(build.faults)
		for _, name := range build.missingImports() {
			snapshot.Build.MissingImports.Add(sidecarViewLine(name))
		}
		for _, module := range build.missingModules {
			snapshot.Build.MissingModules.Add(sidecarViewLine(module))
		}
		snapshot.Build.ErrorText = sidecarShownText(build.errorText)
		snapshot.Build.ToolsErrorId = build.toolsErrorId
	}
	if app.building && snapshot.Build.PhaseId == SidecarGoAppPhaseNone {
		// it began, and has not said where it is
		snapshot.Build.PhaseId = SidecarGoAppPhaseCompile
	}
	if file := app.file; file != nil {
		snapshot.File = &SidecarGoAppFile{
			ByteCount: file.byteCount, GoVersion: sidecarViewLine(file.goVersion), BuiltAtMillis: file.builtAtMillis,
			SourceMoved: page.build != nil && page.build.sourceMoved, HasHole: file.hasHole, IsOlderGo: file.isOlderGo,
		}
		snapshot.Spends = slices.ContainsFunc(file.areas, sidecarGoAppSpends)
	}
	snapshot.SourceCount = len(page.files)
	snapshot.NoSource = !page.hasSource()
	for _, file := range page.files[:min(len(page.files), self.settings.SourceRowCount)] {
		snapshot.Sources.Add(&SidecarGoAppSource{Path: sidecarViewLine(file.path), Address: file.address, ByteCount: file.byteCount})
	}

	for _, question := range app.questions {
		snapshot.Questions.Add(state.questionSnapshot(question, page, self.settings))
	}
	if state.reviewed != nil {
		snapshot.Review = state.reviewSnapshot(page, state.reviewed)
	}
	if state.placesOpen {
		snapshot.Places = state.placesSnapshot(page)
	}
	for _, permission := range page.permissions {
		snapshot.Permissions.Add(permission.snapshot(false))
	}
	snapshot.WithdrawStops = active
	snapshot.DayBudgetNanoUsd = page.dayBudgetNanoUsd
	if 0 < page.dayBudgetNanoUsd {
		snapshot.DayBudgetUsd = sidecarUsdText(page.dayBudgetNanoUsd)
	}
	snapshot.SpentTodayNanoUsd = page.spentTodayNanoUsd
	for _, act := range page.acts {
		snapshot.Acts.Add(&SidecarGoAppAct{
			Key: act.key, AtMillis: act.atMillis, Area: newSidecarGoAppArea(act.area), Call: sidecarViewLine(act.call),
			Thing: sidecarViewLine(act.thing), OutcomeId: act.outcomeId,
		})
	}
	snapshot.HasMoreActs = page.hasMoreActs
	return snapshot
}

// The primary button of the Go app's page, and the one of its build's. Neither
// has one while a card that asks something has its own.
func (self *sidecarGoAppPage) primaries() (primaryId string, buildPrimaryId string) {
	switch {
	case self.building():
		return "", ""
	case self.app.file != nil && !self.buildFailed() && !(self.build != nil && self.build.sourceMoved) && self.canRun():
		buildPrimaryId = SidecarGoAppDoRun
	case self.canBuild():
		buildPrimaryId = SidecarGoAppDoBuild
	}
	switch {
	case 0 < len(self.app.questions):
	case self.app.isActive():
		primaryId = SidecarGoAppDoStop
	case self.canRun():
		primaryId = SidecarGoAppDoRun
	case self.canBuild():
		primaryId = SidecarGoAppDoBuild
	}
	return primaryId, buildPrimaryId
}

func newSidecarGoAppArea(area string) *SidecarGoAppArea {
	id, name := sidecarGoAppAreaOf(area)
	return &SidecarGoAppArea{Id: id, Name: name}
}

func (self *sidecarGoAppRun) snapshot() *SidecarGoAppRun {
	run := &SidecarGoAppRun{
		DeviceId: self.deviceId, DeviceName: sidecarViewLine(self.deviceName), PlaceId: self.placeId, ThisDevice: self.thisDevice,
		StateId: self.stateId, SinceMillis: self.sinceMillis(), Idle: self.running() && self.idle,
		// a device that is off ends it once it is back
		CanStop: self.active(),
		Slow:    self.running() && self.slow,
	}
	if self.stateId == SidecarGoAppStateFailed {
		run.ErrorText = sidecarShownText(self.errorText)
	}
	if !self.thisDevice && !self.online {
		run.SeenAtMillis = self.seenAtMillis
	}
	return run
}

func (self *sidecarGoAppPermission) snapshot(kept bool) *SidecarGoAppPermission {
	return &SidecarGoAppPermission{
		Key: self.key, Area: newSidecarGoAppArea(self.area), Thing: sidecarViewLine(self.thing), AccessId: self.accessId,
		DeviceName: sidecarViewLine(self.deviceName), ExpiresAtMillis: self.expiresAtMillis, Kept: kept,
	}
}

func (self *sidecarGoAppState) questionSnapshot(question *sidecarGoAppQuestion, page *sidecarGoAppPage, settings *sidecarGoAppSettings) *SidecarGoAppQuestion {
	snapshot := &SidecarGoAppQuestion{
		Key: question.key, Digest: question.digest, KindId: question.kindId, Area: newSidecarGoAppArea(question.area),
		Thing: sidecarViewLine(question.thing), AccessIds: NewStringList(), CanAnswer: question.approvalId == "" && page.app.hears(question),
		ApprovalId:  question.approvalId,
		AudienceIds: NewStringList(), DurationsMillis: NewInt64List(),
	}
	if !question.thisDevice {
		snapshot.DeviceName = sidecarViewLine(question.deviceName)
	}
	snapshot.AccessIds.addAll(question.answers()...)
	if question.kindId == SidecarGoAppAskPublish {
		snapshot.Host = sidecarViewLine(question.host)
		snapshot.AudienceIds.addAll(question.audienceIds...)
		snapshot.DurationsMillis.addAll(settings.durationsMillis(question)...)
		snapshot.AudienceId, snapshot.DurationMillis = self.choiceOf(question)
		snapshot.Strangers = sidecarGoAppStrangers(snapshot.AudienceId)
		snapshot.EndsWithApp = question.endsWithApp
		snapshot.CanRunOn = question.endsWithApp && !page.inPage
	}
	return snapshot
}

func (self *sidecarGoAppState) reviewSnapshot(page *sidecarGoAppPage, reviewed *sidecarGoAppReviewed) *SidecarGoAppReview {
	review := reviewed.review
	snapshot := &SidecarGoAppReview{
		Digest: review.digest, Areas: NewSidecarGoAppAreaList(), AgentName: sidecarViewLine(page.app.agentName),
		NeedsBudget: page.dayBudgetNanoUsd == 0 && slices.ContainsFunc(review.areas, sidecarGoAppSpends),
		Rebuilt:     review.rebuilt, Changes: NewSidecarGoAppChangeList(), Permissions: NewSidecarGoAppPermissionList(),
	}
	for _, area := range review.areas {
		snapshot.Areas.Add(newSidecarGoAppArea(area))
	}
	for i, change := range review.changes {
		row := &SidecarGoAppChange{Path: sidecarViewLine(change.path), KindId: change.kindId}
		for _, line := range reviewed.lines[i].getAll() {
			switch line.Kind {
			case SidecarDiffAdded:
				row.AddedCount += 1
			case SidecarDiffRemoved:
				row.RemovedCount += 1
			}
		}
		if slices.Contains(self.openPaths, row.Path) {
			row.Lines = reviewed.lines[i]
		}
		snapshot.Changes.Add(row)
	}
	for _, permission := range review.permissions {
		snapshot.Permissions.Add(permission.snapshot(slices.Contains(self.keptKeys, permission.key)))
	}
	return snapshot
}

func (self *sidecarGoAppState) placesSnapshot(page *sidecarGoAppPage) *SidecarGoAppPlaces {
	snapshot := &SidecarGoAppPlaces{
		Read: self.placesRead.snapshot(), Places: NewSidecarGoAppPlaceList(), Hosts: NewStringList(),
		CanRunOn: self.pickedDeviceId != "" && self.startingDeviceId == "", DataHere: page.dataHere, CanMoveData: page.dataHere && page.canMoveData,
		RunsHere: page.runsHere(),
	}
	if self.places == nil {
		return snapshot
	}
	snapshot.Digest = self.places.digest
	if self.placesReviewed != nil {
		snapshot.Review = self.reviewSnapshot(page, self.placesReviewed)
	}
	for _, place := range self.places.places {
		snapshot.Places.Add(&SidecarGoAppPlace{
			DeviceId: place.deviceId, DeviceName: sidecarViewLine(place.deviceName), PlaceId: place.placeId, Online: place.online,
			Running: place.running, CanPick: place.canPick(), Picked: place.deviceId == self.pickedDeviceId,
		})
	}
	for _, host := range self.places.hosts {
		snapshot.Hosts.Add(sidecarViewLine(host))
	}
	return snapshot
}

func (self *sidecarGoAppState) faultsSnapshot(held *sidecarWindow[SidecarGoAppFault]) *SidecarGoAppFaults {
	count := 0
	if self.page != nil && self.page.build != nil {
		count = len(self.page.build.faults)
	}
	snapshot := &SidecarGoAppFaults{
		Count: count, Size: sidecarSizeOf(count), Groups: self.faultGroups, Search: self.faultSearch, Path: self.faultPath,
		Filtered: self.faultFiltered, Found: self.faultFound, Rows: NewSidecarGoAppFaultList(),
	}
	snapshot.CanSearch = snapshot.Size == SidecarSizeLarge || self.faultSearch != "" || self.faultFiltered
	snapshot.List = sidecarListWindowOf(&self.faults, held, func(row *SidecarGoAppFault) {
		snapshot.Rows.Add(row)
	})
	return snapshot
}
