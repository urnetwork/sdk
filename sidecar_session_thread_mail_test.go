//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_mail_test.go -- the card of a message an agent read (DESIGN-UI.md Q-UI-147): what it shows is
// the mail tool's, live from the result and later from the person's own mailbox, and nothing is shown of a call that
// failed, of another tool's words or of a message this person can't read.

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	sidecarTestThreadMailRepo = "51000000000000000000000000000000"
	sidecarTestThreadMailId   = "202611/4d000000-0000-0000-0000-000000000001"
)

// The details of a mail_read's result, with the message as the tool returned it, or as the record keeps them.
func sidecarTestThreadMailDetails(messageId string, message string) string {
	details := `{"kind":"mail_read","mail_reference":{"repo_id":"` + sidecarTestThreadMailRepo + `","message_ids":["` + messageId + `"],"start":0,"max_chars":4000,"sign_in_withheld":false}`
	if message != "" {
		details += `,"messages":[` + message + `]`
	}
	return details + `}`
}

const sidecarTestThreadMailMessage = `{"id":"` + sidecarTestThreadMailId + `","repo":"r","address":"bo@acme.root.example",
	"from":"\"Ada\u202e L\" <ada@sender.example>","subject":"Lunch"}`

func sidecarTestThreadMailCall(name string, details string, isError bool) []string {
	end := `{"type":"tool_execution_end","toolCallId":"m1",` + name + `,"result":{"content":[{"type":"text","text":"{\"text\":\"Hi\"}"}],"details":` + details + `},"isError":`
	if isError {
		end += `true}`
	} else {
		end += `false}`
	}
	return []string{`{"type":"tool_execution_start","toolCallId":"m1",` + name + `,"args":{"id":"` + sidecarTestThreadMailId + `","subject":"the model's"}}`, end}
}

func TestSidecarThreadMailIsWhatTheToolReturned(t *testing.T) {
	const read = `"toolName":"mail_read"`
	card := &SidecarThreadMail{Address: "bo@acme.root.example", Sender: "Ada L", Subject: "Lunch"}
	for _, c := range []struct {
		name    string
		tool    string
		details string
		isError bool
		want    *SidecarThreadMail
	}{
		{name: "a read", tool: read, details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, sidecarTestThreadMailMessage), want: card},
		{name: "as ur's command", tool: `"toolName":"ur","commandTool":"mail_read"`,
			details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, sidecarTestThreadMailMessage), want: card},
		{name: "no name and no subject", tool: read,
			details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, `{"id":"`+sidecarTestThreadMailId+`","address":"bo@acme.root.example","from":"ada@sender.example"}`),
			want:    &SidecarThreadMail{Address: "bo@acme.root.example", Sender: "ada@sender.example"}},
		{name: "a call that failed", tool: read, details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, sidecarTestThreadMailMessage), isError: true},
		{name: "another tool that says the same", tool: `"toolName":"mcp_mail"`, details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, sidecarTestThreadMailMessage)},
		{name: "a name that only looks the same", tool: `"toolName":"mail_\u200bread"`,
			details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, sidecarTestThreadMailMessage)},
		{name: "a list of mail", tool: `"toolName":"mail_list"`, details: sidecarTestThreadMailDetails(sidecarTestThreadMailId, sidecarTestThreadMailMessage)},
		{name: "another message than the one read", tool: read, details: sidecarTestThreadMailDetails("202611/4d000000-0000-0000-0000-000000000002", sidecarTestThreadMailMessage)},
		{name: "no message", tool: read, details: `{"mail_reference":{"repo_id":"","message_ids":[]},"messages":[` + sidecarTestThreadMailMessage + `]}`},
	} {
		tool := sidecarThreadRowsOf(foldSidecarThread(sidecarTestThreadMailCall(c.tool, c.details, c.isError)...), SidecarThreadTool)[0].Tool
		if (tool.Mail == nil) != (c.want == nil) || c.want != nil && *tool.Mail != *c.want {
			t.Errorf("%s: the card is %+v", c.name, tool.Mail)
		}
	}
}

// A source that has the person's mailbox.
type sidecarTestMailSource struct {
	sidecarTestThreadSource
	refMails map[sidecarThreadMailRef]*SidecarThreadMail
	asked    chan []sidecarThreadMailRef
	// the mailbox does not answer
	offline atomic.Bool
}

func (self *sidecarTestMailSource) mails(ctx context.Context, refs []sidecarThreadMailRef) (map[sidecarThreadMailRef]*SidecarThreadMail, []sidecarThreadMailRef) {
	self.asked <- refs
	if self.offline.Load() {
		return nil, refs
	}
	return self.refMails, nil
}

// A call of mail_read in the record alone, as a run that went on before the thread opened.
func (self *sidecarTestThread) recordMailRead(callId string, messageId string, isError bool) {
	self.record(sidecarTestMessageEntry(sidecarTestJsonObject{"role": "assistant", "stopReason": "toolUse", "content": []sidecarTestJsonObject{
		{"type": "toolCall", "id": callId, "name": "mail_read", "arguments": sidecarTestJsonObject{"id": messageId}},
	}}))
	reference := sidecarTestJsonObject{"repo_id": sidecarTestThreadMailRepo, "message_ids": []string{messageId}, "sign_in_withheld": true, "text_sha256": "00"}
	if isError {
		reference = sidecarTestJsonObject{"repo_id": "", "message_ids": []string{}}
	}
	self.record(sidecarTestMessageEntry(sidecarTestJsonObject{"role": "toolResult", "toolCallId": callId, "toolName": "mail_read", "isError": isError,
		"content": []sidecarTestJsonObject{sidecarTestTextBlock("[mail reference: 1 messages, sha256 00]")},
		"details": sidecarTestJsonObject{"mail_reference": reference}}))
	self.start.leafItemId = self.leafId
}

// The card of each call shown, "" for none.
func (self *sidecarTestThreadApp) mails() map[string]string {
	cards := map[string]string{}
	for _, row := range self.holder.rows {
		if row.Tool != nil {
			cards[row.Tool.CallId] = ""
			if mail := row.Tool.Mail; mail != nil {
				cards[row.Tool.CallId] = strings.Join([]string{mail.Address, mail.Sender, mail.Subject}, ", ")
			}
		}
	}
	return cards
}

// The record keeps no sender or subject: each message is looked up once, a call that failed asks for nothing, and a
// message the person can't read has no card.
func TestSidecarThreadMailOfTheRecordIsLookedUp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const away = "202611/4d000000-0000-0000-0000-000000000002"
		thread := newSidecarTestThread(t)
		thread.recordMailRead("m1", sidecarTestThreadMailId, false)
		thread.recordMailRead("m2", away, false)
		thread.recordMailRead("m3", sidecarTestThreadMailId, true)
		thread.recordMailRead("m4", sidecarTestThreadMailId, false)
		known := sidecarThreadMailRef{repoId: sidecarTestThreadMailRepo, messageId: sidecarTestThreadMailId, signInWithheld: true}
		gone := sidecarThreadMailRef{repoId: sidecarTestThreadMailRepo, messageId: away, signInWithheld: true}
		source := &sidecarTestMailSource{
			sidecarTestThreadSource: sidecarTestThreadSource{thread},
			refMails:                map[sidecarThreadMailRef]*SidecarThreadMail{known: {Address: "bo@acme.root.example", Sender: "Ada", Subject: "Lunch"}},
			asked:                   make(chan []sidecarThreadMailRef, 8),
		}
		app := newSidecarTestAwayApp(t, ownerCtx, source)
		app.Start()
		sidecarViewSettle()

		if refs := <-source.asked; !slices.Equal(refs, []sidecarThreadMailRef{known, gone}) {
			t.Errorf("asked for %+v", refs)
		}
		app.app.read()
		card := "bo@acme.root.example, Ada, Lunch"
		want := map[string]string{"m1": card, "m2": "", "m3": "", "m4": card}
		for callId, mail := range app.mails() {
			if mail != want[callId] {
				t.Errorf("%s: the card is %q", callId, mail)
			}
		}
		if len(app.mails()) != len(want) {
			t.Errorf("the calls are %v", app.mails())
		}

		// read again: what is known stays, and the one that couldn't be shown is asked for again
		app.Refresh()
		sidecarViewSettle()
		if refs := <-source.asked; !slices.Equal(refs, []sidecarThreadMailRef{gone}) || len(source.asked) != 0 {
			t.Errorf("asked again for %+v, and %d more", refs, len(source.asked))
		}
		app.app.read()
		if mail := app.mails()["m1"]; mail != card {
			t.Errorf("the card after a refresh is %q", mail)
		}
		app.Close()
	})
}

// A mailbox that doesn't answer as the thread opens, as on a phone that has only just started, is asked again by itself,
// more and more rarely, until it does: the card comes with no pull. A message that isn't there is asked for once.
func TestSidecarThreadMailThatDidNotAnswerIsLookedUpAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.recordMailRead("m1", sidecarTestThreadMailId, false)
		thread.recordMailRead("m2", "202611/4d000000-0000-0000-0000-000000000002", false)
		known := sidecarThreadMailRef{repoId: sidecarTestThreadMailRepo, messageId: sidecarTestThreadMailId, signInWithheld: true}
		source := &sidecarTestMailSource{
			sidecarTestThreadSource: sidecarTestThreadSource{thread},
			refMails:                map[sidecarThreadMailRef]*SidecarThreadMail{known: {Address: "bo@acme.root.example", Sender: "Ada", Subject: "Lunch"}},
			asked:                   make(chan []sidecarThreadMailRef, 256),
		}
		asks := func() (count int) {
			for ; 0 < len(source.asked); count += 1 {
				<-source.asked
			}
			return
		}
		source.offline.Store(true)
		app := newSidecarTestAwayApp(t, ownerCtx, source)
		app.Start()
		sidecarViewSettle()
		asks()
		time.Sleep(10 * time.Minute)
		if count, limit := asks(), int(10*time.Minute/sidecarViewAgainIntervalMax)+1; count == 0 || limit < count {
			t.Errorf("the mailbox was asked %d times in 10 minutes, not 1 to %d", count, limit)
		}
		app.app.read()
		if cards := app.mails(); cards["m1"] != "" || cards["m2"] != "" {
			t.Errorf("the cards are %v with no mailbox", cards)
		}

		source.offline.Store(false)
		sidecarViewSettle()
		app.app.read()
		if cards := app.mails(); cards["m1"] != "bo@acme.root.example, Ada, Lunch" || cards["m2"] != "" {
			t.Errorf("the cards are %v once the mailbox answers", cards)
		}
		asks()
		time.Sleep(10 * time.Minute)
		if count := asks(); count != 0 {
			t.Errorf("a mailbox that answered was asked %d times more", count)
		}
		app.Close()
	})
}
