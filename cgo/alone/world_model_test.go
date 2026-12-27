//go:build sidecar_alone

package alone

// world_model_test.go -- the models of the journeys. What a model says is written down here beforehand, and the app reaches
// it as it reaches a real one: the private model through our own server's compute, and a company's service under the person's
// own key. A script belongs to one talk, whose word the person's messages carry (bot_test.go). A model only speaks: what an
// app does about it is the app's.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"
)

// The private model that our server sells, as an app's pages name it, and by its whole name, which `ur models` lists and an agent
// asks for: its provider, its name and how much it thinks.
const (
	privateModel      = "journey-27b"
	privateModelWhole = "chutes-journey-27b-low"
)

// What the model says once.
type turn struct {
	// What it answers: "say", a person's or another agent's words; "result", a tool's; "" takes both.
	After string `json:"after,omitempty"`
	// What the newest message has to hold.
	Has   string `json:"has,omitempty"`
	Think string `json:"think,omitempty"`
	Text  string `json:"text,omitempty"`
	Calls []call `json:"calls,omitempty"`
	// Keeps the answer open after its text until LetGo.
	Hold bool `json:"hold,omitempty"`
	// Refuses with this status.
	Status int `json:"status,omitempty"`
}

// A tool that the model calls.
type call struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// What a model was asked.
type modelAsk struct {
	Model string `json:"model"`
	// the person's own key that it came with, by its name here
	Key      string   `json:"key"`
	Role     string   `json:"role"`
	Text     string   `json:"text"`
	Tools    []string `json:"tools"`
	Messages int      `json:"messages"`
	Bytes    int      `json:"bytes"`
	Answered bool     `json:"answered"`
	Whole    bool     `json:"whole"`
}

type modelHeard struct {
	Asks []modelAsk `json:"asks"`
	// What the harness asked by itself and no turn was for: a check of the work, or a long talk in short. The model let it go on.
	Beside []modelAsk `json:"beside"`
	// turns that nothing has asked for yet
	Left int `json:"left"`
}

// A word that stands in no other talk.
func newTalk() string { return "talk" + rand.Text()[:14] }

func (self *World) script(t *testing.T, talk string, turns ...turn) {
	t.Helper()
	encoded, err := json.Marshal(turns)
	if err != nil {
		t.Fatal(err)
	}
	self.ask(t, "/model/script", url.Values{"talk": {talk}, "turns": {string(encoded)}})
}

func (self *World) heard(t *testing.T, talk string) *modelHeard {
	t.Helper()
	heard := &modelHeard{}
	if err := json.Unmarshal([]byte(self.ask(t, "/model/heard", url.Values{"talk": {talk}})), heard); err != nil {
		t.Fatal(err)
	}
	return heard
}

func (self *World) awaitHeard(t *testing.T, talk string, what string, is func(heard *modelHeard) bool) *modelHeard {
	t.Helper()
	for end := time.Now().Add(waitTimeout); ; time.Sleep(500 * time.Millisecond) {
		heard := self.heard(t, talk)
		if is(heard) {
			return heard
		}
		if !time.Now().Before(end) {
			t.Fatalf("the model waited for %s: %+v; asked outside a talk: %+v", what, heard, self.heard(t, "").Asks)
		}
	}
}

// Lets the answers go on that turn.Hold keeps open.
func (self *World) letGo(t *testing.T, talk string) {
	t.Helper()
	self.ask(t, "/model/go", url.Values{"talk": {talk}})
}

// A key that a company gave the person, and the host of its service.
func (self *World) providerKey(t *testing.T, name string) (key string, host string) {
	t.Helper()
	key = "sk-" + rand.Text()
	return key, self.ask(t, "/model/key", url.Values{"key": {key}, "name": {name}})
}

const usd = int64(1_000_000_000)

// Credits for the network's compute balance have arrived.
func (self *World) credit(t *testing.T, networkId string, nanoUsd int64) {
	t.Helper()
	self.ask(t, "/credit", url.Values{"network_id": {networkId}, "nano_usd": {fmt.Sprint(nanoUsd)}})
}
