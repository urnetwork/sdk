//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// The asks with what was posted of them, each answered by answer.
func newAnsweredPageNetworkAsks(t *testing.T, answer func(asks *pageNetworkAsks, ask *pageNetworkAsk)) (*pageNetworkAsks, *[]*pageNetworkAsk) {
	posted := []*pageNetworkAsk{}
	var asks *pageNetworkAsks
	asks = newPageNetworkAsks(func(change []byte) {
		value := &pageNetworkAskChange{}
		if err := json.Unmarshal(change, value); err != nil || value.NetworkAsk == nil {
			t.Errorf("posted %s: %v", change, err)
			return
		}
		posted = append(posted, value.NetworkAsk)
		answer(asks, value.NetworkAsk)
	})
	return asks, &posted
}

func TestPageNetworkAskIsAnsweredOnce(t *testing.T) {
	asks, posted := newAnsweredPageNetworkAsks(t, func(asks *pageNetworkAsks, ask *pageNetworkAsk) {
		if asks.answer("another", 200, nil) || !asks.answer(ask.Id, 403, []byte(`{"ok":false}`)) || asks.answer(ask.Id, 200, nil) {
			t.Errorf("an answer counts for its own ask, once")
		}
	})
	status, body, err := asks.Ask(t.Context(), "dns_connect", []byte(`{"domain":"example.org"}`))
	if err != nil || status != 403 || string(body) != `{"ok":false}` {
		t.Errorf("status %d, body %s, err %v", status, body, err)
	}
	if len(*posted) != 1 || (*posted)[0].Name != "dns_connect" || string((*posted)[0].Body) != `{"domain":"example.org"}` || len(asks.open) != 0 {
		t.Errorf("posted %+v, open %d", *posted, len(asks.open))
	}
}

func TestPageNetworkAskWithoutAnAnswer(t *testing.T) {
	asks, _ := newAnsweredPageNetworkAsks(t, func(asks *pageNetworkAsks, ask *pageNetworkAsk) { asks.answer(ask.Id, 0, nil) })
	if _, _, err := asks.Ask(t.Context(), "dns", nil); !errors.Is(err, errPageNetworkUnanswered) {
		t.Errorf("err %v", err)
	}
}

func TestPageNetworkAskEndsWithItsCaller(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	asks, posted := newAnsweredPageNetworkAsks(t, func(asks *pageNetworkAsks, ask *pageNetworkAsk) { cancel() })
	if _, _, err := asks.Ask(ctx, "dns", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("err %v", err)
	}
	if len(*posted) != 2 || !(*posted)[1].Done || (*posted)[1].Id != (*posted)[0].Id || (*posted)[1].Name != "" || len(asks.open) != 0 {
		t.Errorf("posted %+v, open %d", *posted, len(asks.open))
	}
	if asks.answer((*posted)[0].Id, 200, nil) {
		t.Errorf("a late answer reaches nobody")
	}
	if _, _, err := asks.Ask(ctx, "dns", nil); !errors.Is(err, context.Canceled) || len(*posted) != 2 {
		t.Errorf("an ended caller asks nothing: %v", err)
	}
}

func TestPageNetworkAsksAreBounded(t *testing.T) {
	asks := newPageNetworkAsks(func(change []byte) {})
	for i := range pageNetworkAskOpenMaxCount {
		asks.open[string(rune('a'+i))] = make(chan *pageNetworkAnswer, 1)
	}
	if _, _, err := asks.Ask(t.Context(), "dns", nil); !errors.Is(err, errPageNetworkBusy) {
		t.Errorf("err %v", err)
	}
}

func TestPageControllersTakeTheAnswerOfAnOpenAsk(t *testing.T) {
	controllers := newTestPageControllers(t)
	answered := make(chan *pageNetworkAnswer, 1)
	controllers.networkAsks.open["a"] = answered
	for fields, want := range map[string]string{
		`"op":"network_answer","ask":"a","status":200`:               "invalid",
		`"op":"network_answer","ask":"a","answer":"{}"`:              "invalid",
		`"op":"network_answer","ask":"b","status":200,"answer":"{}"`: "not_found",
	} {
		if _, code := controllers.ask(t, fields); code != want {
			t.Errorf("%s answered %q, wanted %q", fields, code, want)
		}
	}
	controllers.isAdmitted = false
	if _, code := controllers.ask(t, `"op":"network_answer","ask":"a","status":200,"answer":"{}"`); code != "unavailable" {
		t.Errorf("a browser that isn't admitted: %q", code)
	}
	controllers.isAdmitted = true
	if _, code := controllers.ask(t, `"op":"network_answer","ask":"a","status":200,"answer":"{}"`); code != "" {
		t.Errorf("the answer: %q", code)
	}
	if answer := <-answered; answer.status != 200 || string(answer.body) != "{}" {
		t.Errorf("answer %+v", answer)
	}
	// a large Team's own DNS records are longer than any other request may be
	long := strings.Repeat("x", 2*pageControllerRequestMaxByteCount)
	controllers.networkAsks.open["a"] = answered
	if _, code := controllers.ask(t, `"op":"network_answer","ask":"a","status":200,"answer":"`+long+`"`); code != "" {
		t.Errorf("a long answer: %q", code)
	} else if answer := <-answered; len(answer.body) != len(long) {
		t.Errorf("%d bytes came of %d", len(answer.body), len(long))
	}
	if _, code := controllers.ask(t, `"op":"view_act","view":"a","controller":"memory","action":"search","args":{"query":"`+long+`"}`); code != "invalid" {
		t.Errorf("another request as long: %q", code)
	}
}

// What a sheet of the key origin's shows or takes never passes ur.io's page, whose requests its controllers therefore
// don't have, but for the seven that change who is in a Team, or has access to it, or which devices it has: each says why it holds no secret, and goes to the
// page under its own name, with its own body, and back with the server's answer.
func TestPageFrameAsksThePageForSevenRequestsAlone(t *testing.T) {
	names := []string{}
	for name, why := range pageFrameNetworkNames {
		names = append(names, name)
		if why == "" {
			t.Errorf("%s has no reason", name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"team_client_remove", "team_invite", "team_key", "team_key_end", "team_remove", "team_restore", "team_suspend"}) {
		t.Fatalf("let through: %q", names)
	}
	page, posted := newAnsweredPageNetworkAsks(t, func(asks *pageNetworkAsks, ask *pageNetworkAsk) {
		asks.answer(ask.Id, 200, []byte(`{"answer":"`+ask.Name+`"}`))
	})
	asks := &pageFrameNetworkAsks{asks: page}
	for _, name := range []string{"dns", "dns_connect", "dns_dmarc_manage", "dns_custom_host_add", "team_invites", "Team_remove", ""} {
		if _, _, err := asks.Ask(t.Context(), name, []byte(`{"secret":"s"}`)); !errors.Is(err, errPageNetworkFramed) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if len(*posted) != 0 {
		t.Fatalf("%d requests posted", len(*posted))
	}
	for i, name := range names {
		status, answer, err := asks.Ask(t.Context(), name, []byte(`{"member_id":"m"}`))
		if err != nil || status != 200 || string(answer) != `{"answer":"`+name+`"}` {
			t.Errorf("%s: %d %s %v", name, status, answer, err)
		}
		if len(*posted) != i+1 || (*posted)[i].Name != name || string((*posted)[i].Body) != `{"member_id":"m"}` {
			t.Fatalf("%s: the page heard %+v", name, *posted)
		}
	}
}
