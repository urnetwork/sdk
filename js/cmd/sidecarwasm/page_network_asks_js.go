//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

// page_network_asks_js.go -- the few requests to the network's API that only the
// person's own sign-in may make. That sign-in is the page's and stays there: the
// Worker names one request of the frame's closed list, with its body, and the page gets
// it beside the views' changes as {network_ask: {id, name, body}}. The page sends it by
// its own route for that name and hands back the status and the body with
// network_answer, once for each id; status 0 says that no answer came. {network_ask:
// {id, done}} ends one that is needed no more.
//
// Nobody signed the answer: it is what the page says that the API said. What depends
// on it is checked against what this Sidecar knows itself.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/urnetwork/sdk"
)

// More than the acts and the reads of the open screens ask at once.
const pageNetworkAskOpenMaxCount = 8

const pageNetworkAnswerOperation = "network_answer"

var (
	errPageNetworkBusy       = fmt.Errorf("%w: too many requests wait for the page", sdk.ErrSidecarPageNetworkUnsent)
	errPageNetworkUnanswered = errors.New("no answer to the page's request")
)

type pageNetworkAsk struct {
	Id   string          `json:"id"`
	Name string          `json:"name,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
	Done bool            `json:"done,omitempty"`
}

type pageNetworkAskChange struct {
	NetworkAsk *pageNetworkAsk `json:"network_ask"`
}

// The requests that a controller of the key origin's own sheets may have ur.io's page make. That page sees all of a
// request and of its answer, and could answer anything itself, so neither may hold or decide on what such a sheet keeps
// from it. A name comes in here with the reason that it holds nothing of a secret (decision 1485).
var pageFrameNetworkNames = map[string]string{
	// The address, the role and the days, which the page named to the sheet itself, and the server's half of the link.
	// The other half, without which nobody is let in, is drawn here after the answer and never leaves the key origin
	// (sidecar's SidecarInviter.Link, which refuses an answer that brings one).
	"team_invite": "the server's half of an invite's link",
	// Whom it is about, which the page named to the sheet itself, what this device signed about that, and what the server
	// ended. The statement is good for this one act, once and for minutes, which the person just said yes to here. Who is
	// out of the Team is decided by the log's own statement that follows, and not by this answer.
	"team_remove": "a member's id, the statement for this one act, and counts",
	// The same, and whether their access is ended now. The signed log changes by neither.
	"team_suspend": "a member's id, the statement for this one act, and a yes or no",
	"team_restore": "a member's id, the statement for this one act, and a yes or no",
	// Which device is ended, that the page named to the sheet itself, and the statement for that alone.
	"team_client_remove": "a device's id, and the statement for this one act",
	// The role's tag, the count and the days, and the server's half of an auth key: whoever shows that alone waits for a
	// person's yes, as with every key that the page makes by its own sign-in. The seeds, by which nobody is asked, are made
	// here, and the whole key is drawn here alone (sidecar's MakePreApprovedAuthKey). The key names the network's own log, so
	// another network's half in its place lets nobody in anywhere.
	"team_key": "the server's half of an auth key",
	// Which key ends, one that nobody was given.
	"team_key_end": "an auth key's id",
}

var errPageNetworkFramed = fmt.Errorf("%w: a sheet of the key origin's has ur.io's page send no such request", sdk.ErrSidecarPageNetworkUnsent)

// The page's network as those controllers have it.
type pageFrameNetworkAsks struct {
	asks sdk.SidecarPageNetwork
}

func (self *pageFrameNetworkAsks) Ask(ctx context.Context, name string, body []byte) (int, []byte, error) {
	if pageFrameNetworkNames[name] == "" {
		return 0, nil, errPageNetworkFramed
	}
	return self.asks.Ask(ctx, name, body)
}

type pageNetworkAnswer struct {
	status int
	body   []byte
}

// See sdk.SidecarPageNetwork.
type pageNetworkAsks struct {
	post func(change []byte)

	stateLock sync.Mutex
	open      map[string]chan *pageNetworkAnswer
}

func newPageNetworkAsks(post func(change []byte)) *pageNetworkAsks {
	return &pageNetworkAsks{post: post, open: map[string]chan *pageNetworkAnswer{}}
}

func (self *pageNetworkAsks) Ask(ctx context.Context, name string, body []byte) (int, []byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return 0, nil, err
	}
	id := hex.EncodeToString(random)
	answered := make(chan *pageNetworkAnswer, 1)
	opened := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if pageNetworkAskOpenMaxCount <= len(self.open) {
			return false
		}
		self.open[id] = answered
		return true
	}()
	if !opened {
		return 0, nil, errPageNetworkBusy
	}
	defer self.take(id)
	if err := self.postAsk(&pageNetworkAsk{Id: id, Name: name, Body: body}); err != nil {
		return 0, nil, err
	}
	select {
	case answer := <-answered:
		if answer.status == 0 {
			return 0, nil, errPageNetworkUnanswered
		}
		return answer.status, answer.body, nil
	case <-ctx.Done():
		// a change that was sent may have been made
		self.postAsk(&pageNetworkAsk{Id: id, Done: true})
		return 0, nil, ctx.Err()
	}
}

// Whether id was waiting. Each is answered once.
func (self *pageNetworkAsks) answer(id string, status int, body []byte) bool {
	answered := self.take(id)
	if answered == nil {
		return false
	}
	answered <- &pageNetworkAnswer{status: status, body: body}
	return true
}

func (self *pageNetworkAsks) take(id string) chan *pageNetworkAnswer {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	answered := self.open[id]
	delete(self.open, id)
	return answered
}

func (self *pageNetworkAsks) postAsk(ask *pageNetworkAsk) error {
	encoded, err := json.Marshal(&pageNetworkAskChange{NetworkAsk: ask})
	if err == nil {
		self.post(encoded)
	}
	return err
}
