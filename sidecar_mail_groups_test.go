//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/json"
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
	me, other := sidecar.Id{0x01}, sidecar.Id{0x02}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodIdCreate:
			return map[string]any{"address": map[string]any{"address": "receipts@net.example", "kind": "id", "known": true}}, nil, true
		case sidecarControlMethodIdRemove:
			return map[string]any{"approval_id": approvalId}, nil, true
		case sidecarControlMethodIdGroupCreate, sidecarControlMethodIdGroupAdd, sidecarControlMethodIdGroupRemove:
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
	if group, err := book.CreateGroup(`{"local_part":"cabin","display_name":"Cabin trip","private":true,"member_ids":["` + other.String() + `"]}`); err != nil ||
		!strings.Contains(group, `"ok":true`) {
		t.Fatalf("a group made %s, %v", group, err)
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
			if !strings.Contains(string(request.Params), other.String()) || !strings.Contains(string(request.Params), `"name":"cabin"`) {
				t.Errorf("%s's params %s", request.Method, request.Params)
			}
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
