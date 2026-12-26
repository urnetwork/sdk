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
	"sync"

	"github.com/urnetwork/sdk"
)

// More than the acts and the reads of the open screens ask at once.
const pageNetworkAskOpenMaxCount = 8

const pageNetworkAnswerOperation = "network_answer"

var (
	errPageNetworkBusy       = errors.New("too many requests wait for the page")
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
// from it. None is needed so far: a name comes in here with the reason that it holds nothing of a secret.
var pageFrameNetworkNames = map[string]string{}

var errPageNetworkFramed = errors.New("a sheet of the key origin's asks ur.io's page for nothing")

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
