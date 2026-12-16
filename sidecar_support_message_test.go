//go:build !ios_extension && !js

package sdk

// Support().NewMessage() (sidecar_support_message.go, AN-39): a message's files named by their place in the app's own
// storage, on both backends the same message Send(requestJson) makes of the same bytes; AddFile's and SetFileRoot's
// refusals; the remote backend's refusal past the daemon's request bound before anything is sent; Send answering once
// on a goroutine of its own; and Send(requestJson)'s decoded bytes cleared once the call returns. Synthetic files only,
// each in the test's own directory.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Keeps a view of the borrowed bytes so the test can examine them after Send returns.
type testSupportAttachmentBackend struct {
	*testSupportDaemon
	borrowed [][]byte
}

func (self *testSupportAttachmentBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if sent, ok := params.(*sidecarControlSupportParams); ok {
		for _, file := range sent.Files {
			self.borrowed = append(self.borrowed, file.Data)
		}
	}
	return self.testSupportDaemon.call(ctx, method, params, confirmed, result)
}

func TestSidecarSupportSendClearsDecodedAttachmentBytes(t *testing.T) {
	refusal := &sidecarControlError{Code: -32000, Message: "synthetic refusal"}
	for _, test := range []struct {
		name    string
		refusal error
	}{
		{name: "queued"},
		{name: "refused", refusal: refusal},
	} {
		daemon := &testSupportAttachmentBackend{testSupportDaemon: newTestSupportDaemon(map[string]any{
			sidecarControlMethodSupportSend: &sidecarSupportSendAnswer{
				Result: &sidecar.SupportSendResult{Outcome: sidecar.SupportOutcomeQueued, ClientRef: "abcd"},
			},
		})}
		daemon.refusal = test.refusal
		support := (&Sidecar{remote: daemon}).Support()
		answer, err := support.Send(`{"text":"sample","files":[{"name":"one.txt","data":"c2VsZWN0ZWQ="},null,{"name":"two.txt","data":"ZXhhbXBsZQ=="}]}`)
		if !errors.Is(err, test.refusal) {
			t.Fatalf("%s: Send error: %v, want %v", test.name, err, test.refusal)
		}
		if test.refusal == nil {
			var sent sidecarSupportSendAnswer
			if err := json.Unmarshal([]byte(answer), &sent); err != nil || sent.Result == nil || sent.Result.ClientRef != "abcd" {
				t.Fatalf("%s: Send answer: %q, %v", test.name, answer, err)
			}
		}
		call := daemon.last(t)
		files := testSupportParamsOf(t, call).Files
		if call.method != sidecarControlMethodSupportSend || !call.confirmed || len(files) != 2 || len(daemon.borrowed) != 2 {
			t.Fatalf("%s: Send did not pass the two attachments in a confirmed support call", test.name)
		}
		for i, expected := range []struct{ name, data string }{{"one.txt", "selected"}, {"two.txt", "example"}} {
			if files[i].Name != expected.name || string(files[i].Data) != expected.data {
				t.Fatalf("%s: attachment %d changed before the call encoded it", test.name, i)
			}
			if len(daemon.borrowed[i]) != len(expected.data) || slices.ContainsFunc(daemon.borrowed[i], func(b byte) bool { return b != 0 }) {
				t.Fatalf("%s: attachment %d's decoded buffer was not cleared", test.name, i)
			}
		}
	}
}

// A message whose files come from the app's storage is, on both backends, the message Send(requestJson) makes of the
// same bytes: the outbox holds the same text and the same files, by name, type and size, and both answer queued.
func TestSidecarSupportMessageSendsTheMessageOfItsBytesOnBothBackends(t *testing.T) {
	local := newTestSupportSendingSidecarWith(t, testSupportServiceOn)
	client, backends := newTestSupportBackends(t, local)
	// a message with files names the policy's host before it is kept (initialSupportScope); with no token none posts,
	// so each stays in the outbox to compare
	client.SetSources(&sidecar.SupportSources{
		Policy:      testSupportStatePolicy{},
		Disclosures: testSupportStateDisclosure{current: 2, acknowledged: 2},
		Network:     &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true},
	})
	dir := t.TempDir()
	note := []byte("The VPN drops after sleep.\n")
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte{0x00, 0x01, 0x02, 0xFE, 0xFF}...)
	if err := os.Mkdir(filepath.Join(dir, "shots"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), note, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shots", "screen.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(map[string]any{
		"text": "Two files.", "kind": "bug",
		"files": []map[string]any{{"name": "note.txt", "data": note}, {"name": "screen.png", "data": png}},
	})
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{}
	answerJson, err := backends["local"].Send(string(request))
	refs["bytes"] = testSupportQueuedRef(t, "Send of bytes", answerJson, err)
	for _, name := range []string{"local", "remote"} {
		message := backends[name].NewMessage()
		message.SetText("Two files.")
		message.SetKind("bug")
		if err := message.SetFileRoot(dir); err != nil {
			t.Fatal(err)
		}
		if err := message.AddFile("note.txt", filepath.Join(dir, "note.txt")); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := message.AddFile("screen.png", filepath.Join("shots", "screen.png")); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		answerJson, err := testSupportMessageSend(t, message)
		refs[name] = testSupportQueuedRef(t, name, answerJson, err)
	}
	outbox, err := client.Outbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	views := map[string]*sidecar.SupportPageOutbox{}
	for _, message := range outbox {
		for name, ref := range refs {
			if message.ClientRef == ref {
				views[name] = message
			}
		}
	}
	if len(views) != 3 {
		t.Fatalf("the outbox holds %d of the three messages", len(views))
	}
	want := views["bytes"]
	if want.Text != "Two files." || len(want.Files) != 2 {
		t.Fatalf("the message of bytes reads %+v", want)
	}
	for _, name := range []string{"local", "remote"} {
		if views[name].Text != want.Text || !reflect.DeepEqual(views[name].Files, want.Files) || !reflect.DeepEqual(views[name].Logs, want.Logs) {
			t.Fatalf("%s's message is not Send's: %+v, %+v", name, views[name], want)
		}
	}
	// the app's copies stay where they were; the outbox keeps its own
	if kept, err := os.ReadFile(filepath.Join(dir, "shots", "screen.png")); err != nil || string(kept) != string(png) {
		t.Fatalf("the app's file changed: %v", err)
	}
}

// AddFile refuses file_refused, naming the file, every place Send could not read, and SetFileRoot a root that is not
// the app's own storage apart from the Sidecar's state.
func TestSidecarSupportMessageRefusesEachPlace(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	files := filepath.Join(dir, "files")
	outside := t.TempDir()
	for _, path := range []string{stateDir, files} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{"good.txt": "fine", "binary.bin": "a\x00b"} {
		if err := os.WriteFile(filepath.Join(files, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "away.txt"), []byte("away"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("good.txt", filepath.Join(files, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(files, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	large, err := os.Create(filepath.Join(files, "large.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := large.Truncate(sidecar.DefaultSupportSettings().FileMaxByteCount + 1); err != nil {
		large.Close()
		t.Fatal(err)
	}
	large.Close()
	support := (&Sidecar{remote: newTestSupportDaemon(map[string]any{}), settings: &SidecarSettings{StateDir: stateDir}}).Support()

	message := support.NewMessage()
	requireTestSupportMessageRefusal(t, message.AddFile("good.txt", filepath.Join(files, "good.txt")), 0, "no root")
	for _, root := range []string{"", "files", filepath.Join(dir, "missing"), stateDir, filepath.Join(stateDir, "inner"), dir} {
		if err := message.SetFileRoot(root); !errors.Is(err, errSidecarSupportFileRoot) {
			t.Fatalf("SetFileRoot(%q) answered %v", root, err)
		}
	}
	if err := message.SetFileRoot(files); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, path string }{
		{"outside", filepath.Join(outside, "away.txt")},
		{"a climb", filepath.Join("..", "state")},
		{"a link", "link.txt"},
		{"missing", filepath.Join(files, "missing.txt")},
		{"a directory", "logs"},
		{"past its bound", "large.png"},
		{"the root", files},
		{"empty", ""},
	} {
		requireTestSupportMessageRefusal(t, message.AddFile("file.txt", test.path), 0, test.name)
	}
	requireTestSupportMessageRefusal(t, message.AddFile("a/b.txt", "good.txt"), 0, "a name with a separator")
	for index := range 3 {
		if err := message.AddFile("good.txt", "good.txt"); err != nil {
			t.Fatalf("file %d: %v", index, err)
		}
	}
	requireTestSupportMessageRefusal(t, message.AddFile("good.txt", "good.txt"), 3, "past the count")
	// a type Send refuses is Send's to refuse: AddFile opens the file and reads none of it
	other := support.NewMessage()
	if err := other.SetFileRoot(files); err != nil {
		t.Fatal(err)
	}
	if err := other.AddFile("binary.bin", "binary.bin"); err != nil {
		t.Fatal(err)
	}
}

// On the remote backend, files whose request would pass the daemon's bound are refused file_refused, naming the first
// past it, answered as the daemon answers a refusal, and nothing is sent; files that fit go in a confirmed support.send,
// their bytes as read.
func TestSidecarSupportMessageRemoteRefusesPastTheDaemonsBound(t *testing.T) {
	dir := t.TempDir()
	small := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...)
	big := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 3000)...)
	for name, data := range map[string][]byte{"small.png": small, "big.png": big} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportSend: &sidecarSupportSendAnswer{
			Result: &sidecar.SupportSendResult{Outcome: sidecar.SupportOutcomeQueued, ClientRef: "abcd"},
		},
	})
	support := (&Sidecar{remote: daemon}).Support()
	support.settings.RemoteRequestByteCount = 2048
	support.settings.RemoteEnvelopeByteCount = 256

	message := support.NewMessage()
	message.SetText("Screens.")
	if err := message.SetFileRoot(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"small.png", "big.png"} {
		if err := message.AddFile(name, name); err != nil {
			t.Fatal(err)
		}
	}
	answerJson, err := testSupportMessageSend(t, message)
	answer := &sidecarSupportSendAnswer{}
	if err != nil || json.Unmarshal([]byte(answerJson), answer) != nil || answer.Refusal != string(sidecar.SupportRefusalFileRefused) ||
		answer.Refused == nil || answer.Refused.FileIndex == nil || *answer.Refused.FileIndex != 1 {
		t.Fatalf("Send answered %s, %v", answerJson, err)
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Fatalf("a refused message made %d calls", len(calls))
	}

	fits := support.NewMessage()
	fits.SetText("One screen.")
	if err := fits.SetFileRoot(dir); err != nil {
		t.Fatal(err)
	}
	if err := fits.AddFile("small.png", filepath.Join(dir, "small.png")); err != nil {
		t.Fatal(err)
	}
	answerJson, err = testSupportMessageSend(t, fits)
	testSupportQueuedRef(t, "a message that fits", answerJson, err)
	call := daemon.last(t)
	params := testSupportParamsOf(t, call)
	if call.method != sidecarControlMethodSupportSend || !call.confirmed || params.Text != "One screen." || len(params.Files) != 1 ||
		params.Files[0].Name != "small.png" || string(params.Files[0].Data) != string(small) || params.Network != "the paired network" {
		t.Fatalf("support.send took %s", call.params)
	}
	if encoded, err := json.Marshal(params); err != nil || support.settings.RemoteRequestByteCount-support.settings.RemoteEnvelopeByteCount < int64(len(encoded)) {
		t.Fatalf("the request's params take %d bytes, %v", len(encoded), err)
	}
}

// Send returns before its message is sent and answers once, on a goroutine of its own.
func TestSidecarSupportMessageAnswersOnceOnAGoroutine(t *testing.T) {
	release := make(chan struct{})
	daemon := newTestSupportDaemon(map[string]any{})
	daemon.live = map[string]testSupportLiveMethod{
		sidecarControlMethodSupportSend: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			<-release
			return &sidecarSupportSendAnswer{Result: &sidecar.SupportSendResult{Outcome: sidecar.SupportOutcomeQueued, ClientRef: "abcd"}}, nil
		},
	}
	message := (&Sidecar{remote: daemon}).Support().NewMessage()
	message.SetText("Waiting.")
	callback := newTestSupportSendCallback()
	message.Send(callback)
	select {
	case <-callback.answers:
		t.Fatal("Send answered before its message was sent")
	default:
	}
	close(release)
	answerJson, err := callback.next(t)
	testSupportQueuedRef(t, "the held send", answerJson, err)
	if calls := daemon.taken(); len(calls) != 1 || calls[0].method != sidecarControlMethodSupportSend || !calls[0].confirmed {
		t.Fatalf("the send made %d calls", len(calls))
	}
	select {
	case <-callback.answers:
		t.Fatal("Send answered twice")
	default:
	}
}

func TestSupportMessageSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_support_message.go"}, map[string]string{"SidecarSupport": "struct"})
	for _, finding := range findings {
		t.Error(finding)
	}
}

// A callback that hands each answer to the test.
type testSupportSendCallback struct {
	answers chan testSupportSendAnswer
}

// One answer of a message's Send.
type testSupportSendAnswer struct {
	answerJson string
	err        error
}

func newTestSupportSendCallback() *testSupportSendCallback {
	return &testSupportSendCallback{answers: make(chan testSupportSendAnswer, 4)}
}

// See SidecarSupportSendCallback.
func (self *testSupportSendCallback) Result(answerJson string, err error) {
	self.answers <- testSupportSendAnswer{answerJson: answerJson, err: err}
}

// The next answer, failing the test if none comes in time.
func (self *testSupportSendCallback) next(t *testing.T) (string, error) {
	t.Helper()
	select {
	case answer := <-self.answers:
		return answer.answerJson, answer.err
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("Send did not answer")
		return "", nil
	}
}

// Sends message and waits for its one answer.
func testSupportMessageSend(t *testing.T, message *SidecarSupportMessage) (string, error) {
	t.Helper()
	callback := newTestSupportSendCallback()
	message.Send(callback)
	return callback.next(t)
}

// The client_ref of a queued answer, failing the test for any other.
func testSupportQueuedRef(t *testing.T, what string, answerJson string, err error) string {
	t.Helper()
	answer := &sidecarSupportSendAnswer{}
	if err != nil || json.Unmarshal([]byte(answerJson), answer) != nil || answer.Result == nil ||
		answer.Result.Outcome != sidecar.SupportOutcomeQueued || answer.Result.ClientRef == "" {
		t.Fatalf("%s answered %s, %v", what, answerJson, err)
	}
	return answer.Result.ClientRef
}

// Fails unless err is file_refused naming index.
func requireTestSupportMessageRefusal(t *testing.T, err error, index int, what string) {
	t.Helper()
	var refusal *sidecar.SupportRefusalError
	if !errors.As(err, &refusal) || refusal.Refusal != sidecar.SupportRefusalFileRefused || refusal.FileIndex != index {
		t.Fatalf("%s: AddFile answered %v", what, err)
	}
	if !strings.Contains(err.Error(), "file_refused") {
		t.Fatalf("%s: the error names no code: %v", what, err)
	}
}
