//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// On the remote backend the address and group calls are ur id's: id.create and id.rm unconfirmed, their hold read as
// approval_id; id.group_create, id.group_add and id.group_rm confirmed, the group's display name and member with them;
// id.groups and mail.people plain reads, mapped into the book's state as the core's answers are.
func TestMailGroupsRemoteCallsMatchTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	approvalId := sidecar.NewId()
	me, other, createdRepo := sidecar.Id{0x01}, sidecar.Id{0x02}, sidecar.Id{0x54}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodIdCreate:
			return map[string]any{"address": map[string]any{"address": "receipts@net.example", "kind": "id", "known": true}}, nil, true
		case sidecarControlMethodIdRemove:
			return map[string]any{"approval_id": approvalId}, nil, true
		case sidecarControlMethodIdGroupCreate:
			return map[string]any{"repo_id": createdRepo}, nil, true
		case sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove:
			return map[string]any{}, nil, true
		case sidecarControlMethodIdGroups:
			return map[string]any{"groups": []any{map[string]any{
				"address": "family@net.example", "repo_id": sidecar.Id{0x0f}, "member_ids": []any{me, other}, "known": true, "manages": true,
			}}}, nil, true
		case sidecarControlMethodMailPeople:
			return map[string]any{"people": []any{
				map[string]any{"member_id": me, "role": "owner", "me": true, "addresses": []string{"sam@net.example"}},
				map[string]any{"member_id": other, "role": "member", "addresses": []string{"dana@net.example"}},
			}}, nil, true
		case sidecarControlMethodIdList:
			return map[string]any{"addresses": []any{map[string]any{"address": "sam@net.example", "kind": "id", "known": true}}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	book := remote.GetMail().Book()

	if created, err := book.CreateAddress(`{"local_part":"receipts"}`); err != nil || !strings.Contains(created, `"address":"receipts@net.example"`) {
		t.Fatalf("an address made %s, %v", created, err)
	}
	if held, err := book.DeleteAddress(`{"local_part":"receipts"}`); err != nil || !strings.Contains(held, `"approval_id":"`+approvalId.String()+`"`) {
		t.Fatalf("a removal the gate holds %s, %v", held, err)
	}
	group := testMailBookAction(t, book.CreateGroup, fmt.Sprintf(`{"local_part":"cabin","display_name":"Cabin trip","private":true,"member_ids":[%q]}`, other))
	if !group.Ok || group.RepoId == nil || group.RepoId.id != [16]byte(createdRepo) || len(group.Added) != 1 || group.Added[0].id != [16]byte(other) {
		t.Fatalf("a group made %+v", group)
	}
	if added := testMailBookAction(t, book.AddGroupMembers, fmt.Sprintf(`{"group":"cabin","member_ids":[%q]}`, me)); !added.Ok || len(added.Added) != 1 {
		t.Fatalf("a legacy add %+v", added)
	}
	if removed, err := book.RemoveGroupMember(`{"group":"cabin","member_id":"` + other.String() + `"}`); err != nil || !strings.Contains(removed, `"ok":true`) {
		t.Fatalf("a member removed %s, %v", removed, err)
	}
	state, stateJson := testMailBookState(t, book)
	if len(state.Groups) != 1 || len(state.Groups[0].Members) != 2 || !state.Groups[0].Members[0].Me || state.Groups[0].LocalPart != "family" ||
		state.Groups[0].Members[1].Addresses[0] != "dana@net.example" || len(state.People) != 2 || state.People[1].Role != "member" ||
		len(state.Addresses) != 1 || !state.Addresses[0].Mine {
		t.Fatalf("the state %s", stateJson)
	}

	confirmed := map[string]bool{}
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodIdCreate, sidecarControlMethodIdRemove, sidecarControlMethodIdGroups, sidecarControlMethodMailPeople,
			sidecarControlMethodIdGroupCreate, sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove:
			confirmed[request.Method] = request.UrConfirmed
		}
		if request.Method == sidecarControlMethodIdGroupCreate {
			params := map[string]any{}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params["name"] != "cabin" || params["display_name"] != "Cabin trip" || params["private"] != true {
				t.Errorf("group_create's params %s", request.Params)
			}
		}
		if request.Method == sidecarControlMethodIdGroupAdd || request.Method == sidecarControlMethodIdGroupRemove {
			params := map[string]any{}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params["name"] != "cabin" || params["member_id"] != me.String() && params["member_id"] != other.String() {
				t.Errorf("%s's params %s", request.Method, request.Params)
			}
			if request.Method == sidecarControlMethodIdGroupAdd && params["member_id"] == other.String() {
				if params["expected_repo_id"] != createdRepo.String() {
					t.Errorf("the initial add did not carry the returned repo: %s", request.Params)
				}
			} else if _, ok := params["expected_repo_id"]; ok {
				t.Errorf("a legacy member write carried a repo: %s", request.Params)
			}
		}
		if request.Method == sidecarControlMethodIdRemove && strings.Contains(string(request.Params), `"expected_repo_id"`) {
			t.Errorf("a legacy delete carried a repo: %s", request.Params)
		}
	}
	for method, want := range map[string]bool{
		sidecarControlMethodIdCreate: false, sidecarControlMethodIdRemove: false, sidecarControlMethodIdGroups: false,
		sidecarControlMethodMailPeople: false, sidecarControlMethodIdGroupCreate: true, sidecarControlMethodIdGroupAdd: true,
		sidecarControlMethodIdGroupRemove: true,
	} {
		got, ok := confirmed[method]
		if !ok || got != want {
			t.Errorf("%s: called %v, confirmed %v", method, ok, got)
		}
	}
}

// The remote Book retains its selected repo across writes and uses the daemon's exact stale refusal.
func TestMailGroupsRemoteWritesKeepSelectedRepo(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	createdRepo, staleRepo, approvalId := sidecar.Id{0x52}, sidecar.Id{0x53}, sidecar.Id{0x54}
	addedMember, refusedMember := sidecar.Id{0x01}, sidecar.Id{0x02}
	message := fmt.Errorf("%w: %w", sidecar.ErrMailConfigGroupChanged, sidecar.ErrEvsPathMoved).Error()
	stale := &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: message}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodIdGroupCreate:
			return map[string]any{"repo_id": createdRepo}, nil, true
		case sidecarControlMethodIdGroupAdd:
			if strings.Contains(string(request.Params), refusedMember.String()) {
				return nil, stale, true
			}
			return struct{}{}, nil, true
		case sidecarControlMethodIdGroupRemove:
			return nil, stale, true
		case sidecarControlMethodIdRemove:
			if strings.Contains(string(request.Params), createdRepo.String()) {
				return map[string]any{"approval_id": approvalId}, nil, true
			}
			return nil, stale, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	book := remote.GetMail().Book()

	created := testMailBookAction(t, book.CreateGroup, fmt.Sprintf(`{"local_part":"family","member_ids":[%q,%q]}`, addedMember, refusedMember))
	if !created.Ok || created.RepoId == nil || created.RepoId.id != [16]byte(createdRepo) || len(created.Added) != 1 ||
		created.Added[0].id != [16]byte(addedMember) || len(created.Failed) != 1 || created.Failed[0].MemberId.id != [16]byte(refusedMember) ||
		created.Failed[0].Code != "group_changed" || created.Failed[0].Message != message {
		t.Fatalf("a group with one refused initial member %+v", created)
	}
	added := testMailBookAction(t, book.AddGroupMembers, fmt.Sprintf(`{"group":"family","expected_repo_id":%q,"member_ids":[%q]}`, staleRepo, refusedMember))
	if added.Ok || len(added.Added) != 0 || len(added.Failed) != 1 || added.Failed[0].MemberId.id != [16]byte(refusedMember) ||
		added.Failed[0].Code != "group_changed" || added.Failed[0].Message != message {
		t.Fatalf("a stale add %+v", added)
	}
	removed := testMailBookAction(t, book.RemoveGroupMember, fmt.Sprintf(`{"group":"family","expected_repo_id":%q,"member_id":%q}`, staleRepo, refusedMember))
	deleted := testMailBookAction(t, book.DeleteAddress, fmt.Sprintf(`{"local_part":"family","expected_repo_id":%q}`, staleRepo))
	for _, answer := range []*sidecarMailBookAnswer{removed, deleted} {
		if answer.Ok || answer.Code != "group_changed" || answer.Message != message || answer.ApprovalId != nil {
			t.Errorf("a stale write %+v", answer)
		}
	}
	held := testMailBookAction(t, book.DeleteAddress, fmt.Sprintf(`{"local_part":"family","expected_repo_id":%q}`, createdRepo))
	if held.Ok || held.ApprovalId == nil || held.ApprovalId.id != [16]byte(approvalId) {
		t.Fatalf("the scoped delete lost the approval %+v", held)
	}

	var writes []testMailGroupWrite
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodIdGroupCreate, sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove, sidecarControlMethodIdRemove:
			if request.UrConfirmed != (request.Method != sidecarControlMethodIdRemove) {
				t.Errorf("%s went confirmed %v", request.Method, request.UrConfirmed)
			}
			var params sidecarControlIdGroupWriteParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			write := testMailGroupWrite{action: request.Method, group: params.Name, expectedRepoId: params.ExpectedRepoId}
			if params.MemberId != nil {
				write.memberId = sidecar.Id(params.MemberId.id)
			}
			writes = append(writes, write)
		}
	}
	expected := []testMailGroupWrite{
		{action: sidecarControlMethodIdGroupCreate, group: "family"},
		{action: sidecarControlMethodIdGroupAdd, group: "family", expectedRepoId: createdRepo, memberId: addedMember},
		{action: sidecarControlMethodIdGroupAdd, group: "family", expectedRepoId: createdRepo, memberId: refusedMember},
		{action: sidecarControlMethodIdGroupAdd, group: "family", expectedRepoId: staleRepo, memberId: refusedMember},
		{action: sidecarControlMethodIdGroupRemove, group: "family", expectedRepoId: staleRepo, memberId: refusedMember},
		{action: sidecarControlMethodIdRemove, group: "family", expectedRepoId: staleRepo},
		{action: sidecarControlMethodIdRemove, group: "family", expectedRepoId: createdRepo},
	}
	if !slices.Equal(writes, expected) {
		t.Fatalf("daemon writes %+v, want %+v", writes, expected)
	}
}

// An older create still reports success. Its initial members and other scoped writes cannot fall back to an address.
func TestMailGroupsRemoteOlderDaemonKeepsScopedWritesClosed(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	message := `json: unknown field "expected_repo_id"`
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodIdGroupCreate:
			return struct{}{}, nil, true
		case sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove, sidecarControlMethodIdRemove:
			if strings.Contains(string(request.Params), `"expected_repo_id"`) {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: message}, true
			}
			return struct{}{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	book := remote.GetMail().Book()
	member, other, repoId := sidecar.Id{0x01}, sidecar.Id{0x02}, sidecar.Id{0x52}
	created := testMailBookAction(t, book.CreateGroup, fmt.Sprintf(`{"local_part":"family","member_ids":[%q,%q]}`, member, other))
	if !created.Ok || created.RepoId != nil || len(created.Added) != 0 || len(created.Failed) != 2 {
		t.Fatalf("an older create %+v", created)
	}
	for index, id := range []sidecar.Id{member, other} {
		if failure := created.Failed[index]; failure.MemberId.id != [16]byte(id) || failure.Code != sidecarMailCodeUnavailable {
			t.Errorf("an unbound initial member %+v", failure)
		}
	}
	added := testMailBookAction(t, book.AddGroupMembers, fmt.Sprintf(`{"group":"family","expected_repo_id":%q,"member_ids":[%q]}`, repoId, member))
	if added.Ok || len(added.Failed) != 1 || added.Failed[0].Message != message || added.Failed[0].Code != sidecarMailCodeRefused {
		t.Fatalf("the older daemon's scoped add %+v", added)
	}
	removed := testMailBookAction(t, book.RemoveGroupMember, fmt.Sprintf(`{"group":"family","expected_repo_id":%q,"member_id":%q}`, repoId, member))
	deleted := testMailBookAction(t, book.DeleteAddress, fmt.Sprintf(`{"local_part":"family","expected_repo_id":%q}`, repoId))
	for _, answer := range []*sidecarMailBookAnswer{removed, deleted} {
		if answer.Ok || answer.Code != sidecarMailCodeRefused || answer.Message != message {
			t.Errorf("the older daemon's scoped refusal %+v", answer)
		}
	}
	var writes []string
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove, sidecarControlMethodIdRemove:
			writes = append(writes, request.Method)
			if !strings.Contains(string(request.Params), `"expected_repo_id":"`+repoId.String()+`"`) {
				t.Errorf("a write lost its expected repo: %s", request.Params)
			}
		}
	}
	if !slices.Equal(writes, []string{sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove, sidecarControlMethodIdRemove}) {
		t.Fatalf("an older daemon received extra writes: %v", writes)
	}
}

// On the remote backend a burner is burner.create unconfirmed, its label and entry read back and its hold as the
// gate's; burner.burn goes confirmed; burner.pause and burner.ls plain; mail.codes confirmed, a TOTP's source read as
// vault; and mail.coverage answers GetReceiverCoverage.
func TestMailBurnerRemoteCallsMatchTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	approvalId := sidecar.NewId()
	held := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodBurnerCreate:
			if held {
				return map[string]any{"approval_id": approvalId}, nil, true
			}
			return map[string]any{"address": "shop@otter-4821.net.example", "label": "otter-4821", "entry_id": sidecar.Id{0x21},
				"coverage_copy": sidecar.MailIndexerPrompt}, nil, true
		case sidecarControlMethodBurnerBurn, sidecarControlMethodBurnerPause:
			return map[string]any{}, nil, true
		case sidecarControlMethodBurnerList:
			return map[string]any{"burners": []any{map[string]any{"label": "otter-4821", "state": "paused", "created_ms": 1000}}}, nil, true
		case sidecarControlMethodMailCodes:
			return map[string]any{"codes": []any{map[string]any{"code": "418207", "source": "totp", "entry_id": sidecar.Id{0x21}, "time_ms": 1000, "until_ms": 1030}}}, nil, true
		case sidecarControlMethodMailCoverage:
			return map[string]any{"coverage": "indexer"}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	mail := remote.GetMail()

	burner := newTestEvsCallback[*SidecarBurner]()
	mail.CreateBurner("shop.example", burner)
	if result, err := burner.await(t); err != nil || !result.Ok || result.Label != "otter-4821" || result.EntryId == nil ||
		result.EntryId.id != [16]byte(sidecar.Id{0x21}) || result.CoverageCopy != sidecar.MailIndexerPrompt {
		t.Fatalf("a burner %+v, %v", result, err)
	}
	held = true
	waiting := newTestEvsCallback[*SidecarBurner]()
	mail.CreateBurner("news.example", waiting)
	if result, err := waiting.await(t); err != nil || result.Ok || result.Value != sidecarApprovalPendingPrefix+approvalId.String() {
		t.Fatalf("a burner the gate holds %+v, %v", result, err)
	}
	burn := newTestEvsCallback[*SidecarResult]()
	mail.Burn("otter-4821", burn)
	if result, err := burn.await(t); err != nil || !result.Ok {
		t.Fatalf("a burn %+v, %v", result, err)
	}
	book := mail.Book()
	if paused, err := book.PauseCategory(`{"address":"otter-4821","paused":true}`); err != nil || !strings.Contains(paused, `"ok":true`) {
		t.Fatalf("a pause %s, %v", paused, err)
	}
	codes := newTestEvsCallback[*SidecarOneTimeCodes]()
	mail.GetOneTimeCodes(500, codes)
	if result, err := codes.await(t); err != nil || !result.Ok || result.Codes.Len() != 1 || result.Codes.Get(0).Source != sidecarOneTimeCodeSourceVault ||
		result.Codes.Get(0).ExpiresMillis != 1030 || result.Codes.Get(0).EntryId == nil {
		t.Fatalf("codes %+v, %v", result, err)
	}
	if coverage := mail.GetReceiverCoverage(); coverage != SidecarReceiverCoverageIndexer {
		t.Errorf("coverage %q", coverage)
	}
	state, stateJson := testMailBookState(t, book)
	if len(state.Categories) != 1 || state.Categories[0].State != "paused" || state.Coverage != SidecarReceiverCoverageIndexer || state.CoverageCopy != "" {
		t.Errorf("the state %s", stateJson)
	}

	for _, request := range daemon.seen() {
		want, ok := map[string]bool{
			sidecarControlMethodBurnerCreate: false, sidecarControlMethodBurnerBurn: true, sidecarControlMethodBurnerPause: false,
			sidecarControlMethodBurnerList: false, sidecarControlMethodMailCodes: true, sidecarControlMethodMailCoverage: false,
		}[request.Method]
		if ok && request.UrConfirmed != want {
			t.Errorf("%s went confirmed %v", request.Method, request.UrConfirmed)
		}
		if request.Method == sidecarControlMethodMailCodes && !strings.Contains(string(request.Params), `"since_ms":500`) {
			t.Errorf("codes' params %s", request.Params)
		}
	}
}
