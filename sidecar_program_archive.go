//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_archive.go -- what a program's file or share holds (DESIGN-UI
// T15, T16), read from the core's review and held to what was asked. Neither
// carries an instruction or a value that a scan removed.

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Who signs in to a share's agents and file (SidecarProgramContents.Audience,
// SidecarProgramLink.Audience). Keep these untyped so gomobile exports them on
// every app platform.
const (
	// any URnetwork account, in any network
	SidecarShareAnyone = "anyone"
	// the network's members alone
	SidecarShareTeam = "team"
)

// A share of an audience that this version has no word for: a later core can tell
// one, and nothing is said then of who can open the link.
var errSidecarShareAudience = fmt.Errorf("%w: who can open the link is not known here", errSidecarReview)

func isSidecarShareAudience(audience string) bool {
	return audience == SidecarShareTeam || audience == SidecarShareAnyone
}

// Why a share's link may not answer (SidecarProgramContents.Warning), "" for one
// that an always-on device serves.
const (
	// only while one of the devices is online
	SidecarShareNoneAlwaysOn = "none_always_on"
	// no device serves it yet
	SidecarShareNone = "none"
	// kept, and not served until the network's name is proved
	SidecarShareNameUnproved = "host_verification_required"
)

// Something of a kind, and how many. Immutable.
type SidecarProgramCount struct {
	// the core's id of the kind
	Id    string `json:"id"`
	Count int64  `json:"count"`
}

type SidecarProgramCountList struct {
	exportedList[*SidecarProgramCount]
}

func NewSidecarProgramCountList() *SidecarProgramCountList {
	return &SidecarProgramCountList{
		exportedList: *newExportedList[*SidecarProgramCount](),
	}
}

// An agent of the file, untrusted. Immutable.
type SidecarProgramFileAgent struct {
	Name  string `json:"name"`
	Model string `json:"model"`
}

type SidecarProgramFileAgentList struct {
	exportedList[*SidecarProgramFileAgent]
}

func NewSidecarProgramFileAgentList() *SidecarProgramFileAgentList {
	return &SidecarProgramFileAgentList{
		exportedList: *newExportedList[*SidecarProgramFileAgent](),
	}
}

// A file of the history that no scan can read: in the export only when it is
// chosen. Immutable.
type SidecarProgramBinary struct {
	Key       string `json:"key"`
	Type      string `json:"type"`
	ByteCount int64  `json:"byte_count"`
	Included  bool   `json:"included"`
}

type SidecarProgramBinaryList struct {
	exportedList[*SidecarProgramBinary]
}

func NewSidecarProgramBinaryList() *SidecarProgramBinaryList {
	return &SidecarProgramBinaryList{
		exportedList: *newExportedList[*SidecarProgramBinary](),
	}
}

// A device that will serve a share. Immutable.
type SidecarProgramServer struct {
	Key string `json:"key"`
	// the name the person knows it by, untrusted, "" for one not named here
	Name string `json:"name"`
	// an enclave, which is always on
	Enclave bool `json:"enclave"`
}

type SidecarProgramServerList struct {
	exportedList[*SidecarProgramServer]
}

func NewSidecarProgramServerList() *SidecarProgramServerList {
	return &SidecarProgramServerList{
		exportedList: *newExportedList[*SidecarProgramServer](),
	}
}

// What leaves with the file or the share. Immutable.
type SidecarProgramContents struct {
	// as the file has them, untrusted. The description of a share is open to
	// everyone its link is
	Name        string `json:"name"`
	Description string `json:"description"`
	Goal        string `json:"goal"`

	Agents  *SidecarProgramFileAgentList `json:"agents"`
	History bool                         `json:"history"`
	// what it holds, by kind
	Counts *SidecarProgramCountList  `json:"counts"`
	Binary *SidecarProgramBinaryList `json:"binary"`
	// what the scans took out, by rule, the most first
	Removed      *SidecarProgramCountList `json:"removed"`
	RemovedCount int64                    `json:"removed_count"`
	// 0 when it was not said
	ByteCount int64 `json:"byte_count"`

	// of a share: a SidecarShare* audience, its link, and a SidecarShare* warning
	Audience string `json:"audience"`
	Link     string `json:"link"`
	Warning  string `json:"warning"`
	// the audiences the network lets a share take now that this version knows, the
	// narrowest first
	Audiences *StringList `json:"audiences"`
	// what an account of another network would read in the file, in the daemon's
	// words, which Lines has too; empty for a share for the members alone
	StrangerLines *StringList `json:"stranger_lines"`
	// the warning ends when a public index has gathered the share
	UntilIndexer bool `json:"until_indexer"`
	// what the approval says, in the daemon's words
	Lines   *StringList               `json:"lines"`
	Servers *SidecarProgramServerList `json:"servers"`

	// for the answer to its act
	shareId string
	// of a share of the whole program: it was imported from another tool
	isImport bool
}

type sidecarHeldContents = sidecarHeldReview[SidecarProgramContents]

// The kinds of a list of counts, false when one is not whole.
func (self sidecarJsonObject) kinds(name string, idName string) (*SidecarProgramCountList, bool) {
	list := NewSidecarProgramCountList()
	objects, ok := self.wholeObjects(name)
	if !ok {
		return nil, false
	}
	for _, one := range objects {
		count, countRead := one.count("count")
		id := one.shownText(idName)
		if id == "" || !countRead {
			return nil, false
		}
		if 0 < count {
			list.Add(&SidecarProgramCount{Id: id, Count: count})
		}
	}
	return list, true
}

// The review of a file (sidecar.ProgramExportReview) or, with isShare, of a share
// (sidecar.ProgramShareReview) of programId, asked with options.
func newSidecarProgramContents(encoded []byte, programId string, isShare bool, options sidecarJsonObject, now time.Time) (*sidecarHeldContents, error) {
	object := newSidecarJsonObject(encoded)
	held, open := newSidecarHeldReview[SidecarProgramContents](object, now)
	reviewedProgramId, _ := object.id("program_id")
	contents := &SidecarProgramContents{
		Name: object.shownText("name"), Description: object.shownText("description"), Goal: object.shownText("goal"),
		Agents: NewSidecarProgramFileAgentList(), Binary: NewSidecarProgramBinaryList(),
		Lines: NewStringList(), Servers: NewSidecarProgramServerList(), Audiences: NewStringList(), StrangerLines: NewStringList(),
	}
	contents.History = object.flag("history")
	contents.ByteCount, _ = object.count("agentx_byte_count")
	var countsRead, removedRead, removedCountRead bool
	contents.Counts, countsRead = object.kinds("counts", "category")
	contents.Removed, removedRead = object.kinds("removed", "rule")
	contents.RemovedCount, removedCountRead = object.count("removed_count")
	agents, agentsRead := object.wholeObjects("agents")
	binary, binaryRead := object.wholeObjects("binary")
	if !open || reviewedProgramId != programId || !countsRead || !removedRead || !removedCountRead || !agentsRead || len(agents) == 0 || !binaryRead ||
		// history that was not asked for must not leave, nor any that is not counted
		!object.has("history") || contents.History != options.flag("history") || contents.History && !object.has("counts") {
		return nil, errSidecarReview
	}
	for _, one := range agents {
		agent := &SidecarProgramFileAgent{Name: one.shownText("name"), Model: one.shownText("model")}
		if agent.Name == "" {
			return nil, errSidecarReview
		}
		contents.Agents.Add(agent)
	}
	included := []string{}
	for _, one := range binary {
		file := &SidecarProgramBinary{Type: one.shownText("type"), Included: one.flag("included")}
		var sizeRead bool
		file.Key, _ = one.text("id")
		file.ByteCount, sizeRead = one.count("size")
		if file.Key == "" || !sizeRead || !one.has("included") {
			return nil, errSidecarReview
		}
		if file.Included {
			included = append(included, file.Key)
		}
		contents.Binary.Add(file)
	}
	// exactly the files chosen
	chosen := options.shownLines("binary")
	slices.Sort(included)
	slices.Sort(chosen)
	if !slices.Equal(included, chosen) {
		return nil, errSidecarReview
	}
	if isShare {
		if audience, _ := object.text("audience"); !isSidecarShareAudience(audience) {
			return nil, errSidecarShareAudience
		}
		if !contents.setShare(object, options) {
			return nil, errSidecarReview
		}
	}
	held.shown = contents
	return held, nil
}

// The parts only a share has, false for one whose link is not the share's own, for
// one that is for others than were asked for, and for one open to strangers that
// does not say what they would read.
func (self *SidecarProgramContents) setShare(object sidecarJsonObject, options sidecarJsonObject) bool {
	self.shareId, _ = object.text("share_id")
	self.Link, _ = object.text("link")
	self.Audience, _ = object.text("audience")
	self.Warning, _ = object.text("warning")
	self.UntilIndexer = object.flag("until_indexer")
	var linesRead, strangerLinesRead bool
	self.Lines, linesRead = object.names("lines")
	audiences, audiencesRead := object.names("audiences")
	self.StrangerLines, strangerLinesRead = object.names("stranger_lines")
	servers, serversRead := object.wholeObjects("serving")
	if audiencesRead {
		// one that this version has no word for can't be picked here
		for _, audience := range audiences.getAll() {
			if isSidecarShareAudience(audience) {
				self.Audiences.Add(audience)
			}
		}
	}
	asked, _ := options.text("audience")
	if !linesRead || !audiencesRead || !strangerLinesRead || !serversRead || self.shareId == "" || !sidecarShareLinkFits(self.Link, self.shareId) ||
		self.Audience != asked || !self.Audiences.Contains(self.Audience) || (self.Audience == SidecarShareAnyone) != (0 < self.StrangerLines.Len()) {
		return false
	}
	switch self.Warning {
	case "", SidecarShareNoneAlwaysOn, SidecarShareNone, SidecarShareNameUnproved:
	default:
		return false
	}
	for _, one := range servers {
		id, ok := one.id("sidecar_id")
		if !ok {
			return false
		}
		self.Servers.Add(&SidecarProgramServer{Key: id, Enclave: one.flag("enclave")})
	}
	return true
}

// Whether a link is the one a network's programs are shared under, and nothing
// more: a person copies it for others to open.
func sidecarShareLinkFits(link string, shareId string) bool {
	address, err := url.Parse(link)
	return err == nil && address.Scheme == "https" && address.User == nil && address.Port() == "" &&
		strings.HasPrefix(address.Hostname(), "programs-") && !strings.HasSuffix(address.Host, ":") &&
		address.EscapedPath() == "/"+shareId && address.RawQuery == "" && !address.ForceQuery && !strings.Contains(link, "#")
}

// The share as its act answers (sidecar.ProgramShareResult): a
// SidecarReviewStage* value and the warning that then holds.
func (self *SidecarProgramContents) shareOutcome(encoded []byte) (stage string, warning string, err error) {
	object := newSidecarJsonObject(encoded)
	shareId, _ := object.text("share_id")
	link, _ := object.text("link")
	state, _ := object.text("state")
	warning, _ = object.text("warning")
	if shareId != self.shareId || link != self.Link {
		return "", "", errSidecarReview
	}
	_, approvalRead := object.id("approval_id")
	_, entryRead := object.id("entry_id")
	switch {
	case state == "pending" && approvalRead:
		return SidecarReviewStagePending, warning, nil
	case state == "shared" && entryRead:
		return SidecarReviewStageDone, warning, nil
	}
	return "", "", errSidecarReview
}
