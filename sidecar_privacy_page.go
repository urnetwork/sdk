//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_privacy_page.go -- what ur.io's page gets of Privacy's controller
// (T38 to T41). It is a shape of its own, so that a field of the apps'
// snapshot crosses to the page only once it is named here. Every build with the
// controller has it, for its test.

import "github.com/urnetwork/sidecar"

// See SidecarPrivacySnapshot.
type sidecarPrivacyPageSnapshot struct {
	Version             int64                    `json:"version"`
	Loading             bool                     `json:"loading"`
	Busy                bool                     `json:"busy"`
	DeviceOnly          bool                     `json:"device_only"`
	ListUnavailable     bool                     `json:"list_unavailable"`
	SavedUnavailable    bool                     `json:"saved_unavailable"`
	RewritePending      bool                     `json:"rewrite_pending"`
	RescanPending       bool                     `json:"rescan_pending"`
	TeamDeliveryPending bool                     `json:"team_delivery_pending"`
	NoteId              string                   `json:"note_id"`
	QuestionCount       int                      `json:"question_count"`
	DecidedCount        int                      `json:"decided_count"`
	KeptCount           int                      `json:"kept_count"`
	SavedCount          int                      `json:"saved_count"`
	Split               bool                     `json:"split"`
	Entries             []*sidecarPrivacyPageRow `json:"entries"`
	Saved               []*sidecarPrivacyPageRow `json:"saved"`
	// what is flagged in the Team's record, to others and to this person
	TeamNoticeCount int `json:"team_notice_count"`
	TeamFlagCount   int `json:"team_flag_count"`
	// those flagged to this person, and how many follow them
	TeamFlags         []*sidecarPrivacyPageTeamFlag `json:"team_flags"`
	TeamFlagMoreCount int                           `json:"team_flag_more_count"`
	// after a redaction, what it can't reach
	Unreached   string                      `json:"unreached"`
	Caveats     []*sidecarPrivacyPageCaveat `json:"caveats"`
	ExportCount int                         `json:"export_count"`
	NeverLeft   bool                        `json:"never_left"`
	// of the text that is selected in a run, until the person has answered
	Preview *sidecarPrivacyPagePreview `json:"preview"`
}

// See SidecarPrivacyPreview: how much there is, and never the text or a place of it.
type sidecarPrivacyPagePreview struct {
	PlaceCount       int                         `json:"place_count"`
	RunCount         int                         `json:"run_count"`
	MemoryCount      int                         `json:"memory_count"`
	ThreadCount      int                         `json:"thread_count"`
	OtherCount       int                         `json:"other_count"`
	ExportCount      int                         `json:"export_count"`
	NeverLeft        bool                        `json:"never_left"`
	FileRepositories []string                    `json:"file_repositories"`
	Complete         bool                        `json:"complete"`
	Caveats          []*sidecarPrivacyPageCaveat `json:"caveats"`
	NoteId           string                      `json:"note_id"`
}

// See SidecarPrivacyRow. An action names it by index, with the snapshot's version.
type sidecarPrivacyPageRow struct {
	Key       string `json:"key"`
	Index     int    `json:"index"`
	SectionId string `json:"section_id"`
	// a provider's format, else empty: the page has no name for an app's own rule
	Kind          string                      `json:"kind"`
	State         string                      `json:"state"`
	Label         string                      `json:"label"`
	MaskedContext string                      `json:"masked_context"`
	Tail          string                      `json:"tail"`
	Run           string                      `json:"run"`
	Place         string                      `json:"place"`
	DecidedBy     string                      `json:"decided_by"`
	DecidedMs     int64                       `json:"decided_ms"`
	Destination   string                      `json:"destination"`
	FirstSeenMs   int64                       `json:"first_seen_ms"`
	LastUsedMs    int64                       `json:"last_used_ms"`
	Kept          bool                        `json:"kept"`
	CanRedact     bool                        `json:"can_redact"`
	CanKeep       bool                        `json:"can_keep"`
	CanRedactAll  bool                        `json:"can_redact_all"`
	CanErase      bool                        `json:"can_erase"`
	Recommended   bool                        `json:"recommended"`
	Progress      string                      `json:"progress"`
	Reasoning     string                      `json:"reasoning"`
	NoteId        string                      `json:"note_id"`
	Caveats       []*sidecarPrivacyPageCaveat `json:"caveats"`
}

// See SidecarPrivacyTeamFlag.
type sidecarPrivacyPageTeamFlag struct {
	EntryId  string   `json:"entry_id"`
	LogId    string   `json:"log_id"`
	Fields   []string `json:"fields"`
	CanErase bool     `json:"can_erase"`
}

// See SidecarPrivacyCaveat, whose fields these are.
type sidecarPrivacyPageCaveat struct {
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Label    string `json:"label"`
	AtMs     int64  `json:"at_ms"`
	Possible bool   `json:"possible"`
	Rotate   bool   `json:"rotate"`
}

func newSidecarPrivacyPageSnapshot(snapshot *SidecarPrivacySnapshot) *sidecarPrivacyPageSnapshot {
	return &sidecarPrivacyPageSnapshot{
		Version:             snapshot.Version,
		Loading:             snapshot.Loading,
		Busy:                snapshot.Busy,
		DeviceOnly:          snapshot.DeviceOnly,
		ListUnavailable:     snapshot.ListUnavailable,
		SavedUnavailable:    snapshot.SavedUnavailable,
		RewritePending:      snapshot.RewritePending,
		RescanPending:       snapshot.RescanPending,
		TeamDeliveryPending: snapshot.TeamDeliveryPending,
		NoteId:              snapshot.NoteId,
		QuestionCount:       snapshot.Questions,
		DecidedCount:        snapshot.DecidedCount,
		KeptCount:           snapshot.KeptCount,
		SavedCount:          snapshot.SavedCount,
		Split:               snapshot.Split,
		Entries:             sidecarPrivacyPageRows(snapshot.Entries),
		Saved:               sidecarPrivacyPageRows(snapshot.Saved),
		TeamNoticeCount:     snapshot.TeamNoticeCount,
		TeamFlagCount:       snapshot.TeamFlagCount,
		TeamFlags:           sidecarPrivacyPageTeamFlags(snapshot.TeamFlags),
		TeamFlagMoreCount:   snapshot.TeamFlagMoreCount,
		Unreached:           snapshot.Unreached,
		Caveats:             sidecarPrivacyPageCaveats(snapshot.Caveats),
		ExportCount:         snapshot.ExportCount,
		NeverLeft:           snapshot.NeverLeft,
		Preview:             newSidecarPrivacyPagePreview(snapshot.Preview),
	}
}

func sidecarPrivacyPageTeamFlags(flags *SidecarPrivacyTeamFlagList) []*sidecarPrivacyPageTeamFlag {
	rows := []*sidecarPrivacyPageTeamFlag{}
	if flags == nil {
		return rows
	}
	for _, flag := range flags.getAll() {
		row := &sidecarPrivacyPageTeamFlag{EntryId: flag.EntryId, LogId: flag.LogId, Fields: []string{}, CanErase: flag.CanErase}
		if flag.Fields != nil {
			row.Fields = append(row.Fields, flag.Fields.getAll()...)
		}
		rows = append(rows, row)
	}
	return rows
}

func newSidecarPrivacyPagePreview(preview *SidecarPrivacyPreview) *sidecarPrivacyPagePreview {
	if preview == nil {
		return nil
	}
	pagePreview := &sidecarPrivacyPagePreview{
		PlaceCount: preview.PlaceCount, RunCount: preview.RunCount, ExportCount: preview.ExportCount, FileRepositories: []string{},
		MemoryCount: preview.MemoryCount, ThreadCount: preview.ThreadCount, OtherCount: preview.OtherCount, NeverLeft: preview.NeverLeft,
		Complete: preview.Complete, Caveats: sidecarPrivacyPageCaveats(preview.Caveats), NoteId: preview.NoteId,
	}
	if preview.FileRepositories != nil {
		pagePreview.FileRepositories = append(pagePreview.FileRepositories, preview.FileRepositories.getAll()...)
	}
	return pagePreview
}

func sidecarPrivacyPageCaveats(caveats *SidecarPrivacyCaveatList) []*sidecarPrivacyPageCaveat {
	pageCaveats := []*sidecarPrivacyPageCaveat{}
	if caveats == nil {
		return pageCaveats
	}
	for _, caveat := range caveats.getAll() {
		pageCaveat := sidecarPrivacyPageCaveat(*caveat)
		pageCaveats = append(pageCaveats, &pageCaveat)
	}
	return pageCaveats
}

func sidecarPrivacyPageRows(rows *SidecarPrivacyRowList) []*sidecarPrivacyPageRow {
	pageRows := []*sidecarPrivacyPageRow{}
	if rows == nil {
		return pageRows
	}
	for _, row := range rows.getAll() {
		pageRow := &sidecarPrivacyPageRow{
			Key:           row.Key,
			Index:         row.Index,
			SectionId:     row.SectionId,
			State:         row.State,
			Label:         row.Label,
			MaskedContext: row.MaskedContext,
			Tail:          row.Tail,
			Run:           row.Run,
			Place:         row.Place,
			DecidedBy:     row.DecidedBy,
			DecidedMs:     row.DecidedMs,
			Destination:   row.Destination,
			FirstSeenMs:   row.FirstSeenMs,
			LastUsedMs:    row.LastUsedMs,
			Kept:          row.Kept,
			CanRedact:     row.CanRedact,
			CanKeep:       row.CanKeep,
			CanRedactAll:  row.CanRedactAll,
			CanErase:      row.CanErase,
			Recommended:   row.Recommended,
			Progress:      row.Progress,
			Reasoning:     row.Reasoning,
			NoteId:        row.NoteId,
			Caveats:       sidecarPrivacyPageCaveats(row.Caveats),
		}
		if row.KindClass == string(sidecar.ScrubClassVendor) {
			pageRow.Kind = row.Kind
		}
		pageRows = append(pageRows, pageRow)
	}
	return pageRows
}
