//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// Who may change files in which folders, over ur daemon: each call as the daemon takes it, and its replies as the page has
// them.

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The names here are ur's, which registers the calls.
func TestSidecarRepositoryFoldersCallTheDaemonsMethods(t *testing.T) {
	declarations := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "evs_folders_cmd.go"))
	for own, name := range map[string]string{
		sidecarControlMethodEvsFolders:        "urMethodEvsFolders",
		sidecarControlMethodEvsFoldersNames:   "urMethodEvsFoldersNames",
		sidecarControlMethodEvsFoldersChange:  "urMethodEvsFoldersChange",
		sidecarControlMethodEvsFoldersPutBack: "urMethodEvsFoldersPutBack",
		sidecarControlMethodEvsFoldersReset:   "urMethodEvsFoldersReset",
	} {
		if !strings.Contains(declarations[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, declarations[name])
		}
	}
	for declaration, fields := range map[string][]string{
		"urEvsFoldersParams": {
			`json:"network,omitempty"`, `json:"repo_id"`, `json:"branches,omitempty"`, `json:"path,omitempty"`, `json:"limit,omitempty"`,
			`json:"change,omitempty"`, `json:"at,omitempty"`, `json:"subject"`, `json:"folders,omitempty"`, `json:"ref_id"`,
		},
		"urEvsFoldersNamesReply": {`json:"names"`, `json:"more,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(declarations[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}

func TestSidecarRepositoryFoldersOverADaemon(t *testing.T) {
	repoId, memberId, refId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	who := sidecar.RepoFolderWho{Subject: memberId, Kind: sidecar.RepoFolderWhoPerson, Name: "ana@example.com\u202e", ChangesRules: true}
	folders := &sidecar.RepoFolders{
		RepoId: repoId, State: sidecar.RepoFoldersHeld, At: 9, Admin: true, OthersWrite: false, Roles: sidecar.RepoFolderRolesAsk, CanMakeRepo: true,
		Rules:   []*sidecar.RepoFolderRule{nil, {RepoFolderWho: who, Folders: []string{"design "}}},
		People:  []*sidecar.RepoFolderPerson{{MemberId: memberId, Name: "ana@example.com", Own: true, Writes: sidecar.RepoFolderWritesSome, Folders: []string{"design "}, Why: sidecar.RepoFolderWhyRule}},
		Choices: []*sidecar.RepoFolderWho{&who},
		Branches: []*sidecar.RepoFolderBranch{
			{RefId: refId, Name: "ma\nin", State: sidecar.RepoFolderBranchStopped, PersonName: "ben@example.com", Path: "src/\u202emain.go", CanReset: true},
		},
		Breaches: []*sidecar.RepoFolderBreach{{Path: "src/old.go", Kind: string(sidecar.EvsPrefixIgnoredRemove), PersonName: "ben@example.com", AtMillis: 3}}, BreachCount: 4, CanPutBack: true,
		Changes: []*sidecar.RepoFolderChange{{At: 9, AtMillis: 5, Now: true}},
	}
	refusal := ""
	sent := map[string]map[string]any{}
	owner, _ := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !strings.HasPrefix(request.Method, "evs.folders") {
			return nil, nil, false
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Error(err)
		}
		params["confirmed"] = request.UrConfirmed
		sent[request.Method] = params
		if refusal != "" {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refusal}, true
		}
		switch request.Method {
		case sidecarControlMethodEvsFolders:
			return folders, nil, true
		case sidecarControlMethodEvsFoldersNames:
			return map[string]any{"names": []string{"design", "od\u202ed"}}, nil, true
		case sidecarControlMethodEvsFoldersPutBack:
			return map[string]any{"count": 3, "left": 1}, nil, true
		}
		return map[string]any{}, nil, true
	})
	source := &sidecarRepositoryFoldersCoreSource{owner: owner, settings: defaultSidecarRepositoryFoldersSourceSettings()}
	reading, err := source.read(t.Context(), repoId.String())
	if err != nil {
		t.Fatal(err)
	}
	if reading.stateId != SidecarFoldersHeld || reading.at != 9 || !reading.canChange || reading.othersWrite || reading.roleChangeId != SidecarFoldersRolesAsk ||
		!reading.canMakeRepository || reading.breachCount != 4 || !reading.canPutBack || len(reading.rules) != 1 || len(reading.people) != 1 || len(reading.choices) != 1 {
		t.Fatalf("read %+v", reading)
	}
	// a folder comes back as it is named; whatever is only shown can't turn the line around
	if rule := reading.rules[0]; rule.Key != memberId.String() || rule.Who.Name != "ana@example.com" || !rule.Who.CanChangeRules || !slices.Equal(rule.Folders.getAll(), []string{"design "}) {
		t.Errorf("a rule: %+v, %+v", rule, rule.Who)
	}
	if branch := reading.branches[0]; branch.Key != refId.String() || branch.Name != "ma in" || branch.Path != "src/main.go" || branch.StateId != SidecarFoldersBranchStopped || !branch.CanReset {
		t.Errorf("a branch: %+v", branch)
	}
	if breach := reading.breaches[0]; breach.KindId != SidecarFoldersBreachRemoved || breach.PersonName != "ben@example.com" {
		t.Errorf("a change against the rules: %+v", breach)
	}
	if params := sent[sidecarControlMethodEvsFolders]; params["repo_id"] != repoId.String() || params["branches"] != true || params["confirmed"] != false {
		t.Errorf("the read asks %v", params)
	}
	if listing, err := source.folders(t.Context(), repoId.String(), "src"); err != nil || !slices.Equal(listing.names, []string{"design"}) || !listing.more {
		t.Errorf("the folders: %+v, %v", listing, err)
	}

	for actId, change := range sidecarFoldersChanges {
		if err := source.save(t.Context(), sidecarFoldersSaving{repoId: repoId.String(), at: 9, actId: actId, whoKey: memberId.String(), folders: []string{"design "}}); err != nil {
			t.Errorf("%s: %v", actId, err)
		}
		if params := sent[sidecarControlMethodEvsFoldersChange]; params["change"] != change || params["at"] != float64(9) || params["subject"] != memberId.String() || params["confirmed"] != true {
			t.Errorf("%s asks %v", actId, params)
		}
	}
	if count, left, err := source.putBack(t.Context(), repoId.String()); err != nil || count != 3 || left != 1 || sent[sidecarControlMethodEvsFoldersPutBack]["confirmed"] != true {
		t.Errorf("put back %d, left %d, %v", count, left, err)
	}
	if err := source.reset(t.Context(), repoId.String(), refId.String()); err != nil || sent[sidecarControlMethodEvsFoldersReset]["ref_id"] != refId.String() ||
		sent[sidecarControlMethodEvsFoldersReset]["confirmed"] != true {
		t.Errorf("set back %v, %v", sent[sidecarControlMethodEvsFoldersReset], err)
	}

	for text, id := range map[string]string{
		sidecar.ErrAclPrefixRulesMoved.Error():   SidecarFoldersErrorMoved,
		sidecar.ErrRepoFoldersNobody.Error():     SidecarFoldersErrorGone,
		sidecar.ErrRepoFoldersAdmin.Error():      SidecarFoldersErrorElsewhere,
		sidecar.ErrRepoFoldersWaiting.Error():    SidecarFoldersErrorWaiting,
		sidecar.ErrRepoFoldersUpdate.Error():     SidecarFoldersErrorUpdate,
		sidecar.ErrRepoFoldersTooMany.Error():    SidecarFoldersErrorTooMany,
		sidecar.ErrRepoFoldersFull.Error():       SidecarFoldersErrorFull,
		sidecar.ErrRepoFoldersNotAllowed.Error(): SidecarFoldersErrorNotAllowed,
		sidecar.ErrSidecarActPresence.Error():    SidecarFoldersErrorNotConfirmed,
		sidecar.ErrSidecarActPending.Error():     SidecarFoldersErrorUnsure,
		sidecar.ErrEvsGitOutcomePending.Error():  SidecarFoldersErrorUnsure,
		"the disk is made of cheese":             SidecarFoldersErrorFailed,
	} {
		refusal = "the daemon: " + text
		if err := source.save(t.Context(), sidecarFoldersSaving{repoId: repoId.String(), actId: SidecarFoldersActLift}); sidecarFoldersErrorIdOf(err) != id {
			t.Errorf("%q is %q, not %q", text, sidecarFoldersErrorIdOf(err), id)
		}
	}
}
