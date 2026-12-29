//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A member's mail on a device that keeps files with its drafts, as the core does.
type testMailFiles struct {
	*testMailDrafts
	// each file kept, by its draft's key and its id
	files map[string]string
	// what a copy waits for, nil for nothing
	hold      chan struct{}
	attachErr error
}

func (self *testMailFiles) attachFile(ctx context.Context, key string, name string, path string) (*sidecar.MailDraftFile, error) {
	if hold := testMailHeld(self, &self.hold); hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.attachErr != nil {
		return nil, self.attachErr
	}
	file := &sidecar.MailDraftFile{Id: sidecar.NewId(), Name: name, Type: "application/pdf", ByteCount: int64(len(path))}
	self.files[key+" "+file.Id.String()] = path
	return file, nil
}

func (self *testMailFiles) detachFile(ctx context.Context, key string, id sidecar.Id) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	for _, draft := range self.drafts {
		for _, file := range draft.Files {
			if file.Id == id {
				return errors.New("a draft names the file still")
			}
		}
	}
	delete(self.files, key+" "+id.String())
	return nil
}

func (self *testMailFiles) dropDraft(ctx context.Context, key string) error {
	if err := self.testMailDrafts.dropDraft(ctx, key); err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	for name := range self.files {
		if strings.HasPrefix(name, key+" ") {
			delete(self.files, name)
		}
	}
	return nil
}

func (self *testMailFiles) fileCount() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return len(self.files)
}

func testMailAttached(snapshot *SidecarMailComposeSnapshot) string {
	texts := []string{}
	for _, file := range snapshot.Files.getAll() {
		if file.Reading {
			texts = append(texts, file.Name+" reading")
			continue
		}
		if file.Missing {
			texts = append(texts, file.Name+" missing")
			continue
		}
		texts = append(texts, fmt.Sprintf("%s %s %s %d", file.Name, file.Kind, file.Format, file.ByteCount))
	}
	return strings.Join(texts, ", ")
}

// A message to someone, on a device that takes files.
func newTestMailFiles(t *testing.T, ctx context.Context) (*testMailFiles, *testMailCompose) {
	files := &testMailFiles{testMailDrafts: newTestMailDrafts(), files: map[string]string{}}
	outbox := newSidecarMailOutbox(ctx, files, defaultSidecarMailOutboxSettings())
	outbox.attach(files)
	outbox.follow(func() {})
	sidecarViewSettle()
	compose := newTestMailComposeFrom(t, ctx, files, files.testMailPost, newSidecarMailDesk(ctx, files, defaultSidecarMailDeskSettings()), outbox)
	compose.act(compose.Start, func() { compose.Write(testMailSam) })
	compose.act(compose.typeIn(sidecarMailFieldTo, "someone@plain.example"))
	return files, compose
}

// A file is a row at once and holds Send until it is copied. It is in the draft then, in the check, in the next app's
// draft and in what is sent, and what went leaves none behind.
func TestMailAttachGoesWithTheMessage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		snapshot := compose.rest()
		if !snapshot.CanAttach || snapshot.FileMaxCount != 50 || snapshot.FilesMaxByteCount != 35*1000*1000 {
			t.Fatalf("a message without files says %+v", snapshot)
		}
		hold := make(chan struct{})
		files.do(func() { files.hold = hold })
		compose.takeChecks()
		snapshot = compose.act(func() { compose.AttachFile("Lease 2026.pdf", "/lease") })
		if text := testMailAttached(snapshot); text != "Lease 2026.pdf reading" || snapshot.CanSend {
			t.Errorf("while it is copied: %s, can send %t", text, snapshot.CanSend)
		}
		close(hold)
		snapshot = compose.act()
		if text := testMailAttached(snapshot); text != "Lease 2026.pdf document PDF 6" || !snapshot.CanSend || snapshot.FilesByteCount != 6 {
			t.Errorf("once it is copied: %s, can send %t", text, snapshot.CanSend)
		}
		kept := files.kept()
		if len(kept) != 1 || len(kept[0].Files) != 1 {
			t.Fatalf("the device has %d drafts", len(kept))
		}
		compose.rest()
		if checks := compose.takeChecks(); len(checks) != 1 || len(checks[0].files) != 1 || checks[0].key == "" {
			t.Errorf("it was checked %d times", len(checks))
		}
		if back := sidecarMailSendOf(files.kept()[0]); len(back.form.files) != 1 || back.form.files[0].Name != "Lease 2026.pdf" {
			t.Errorf("the next app has %+v", back.form)
		}
		compose.act(compose.Send)
		if sent := files.answer(t, nil).draft; len(sent.files) != 1 || sent.key == "" {
			t.Fatalf("what is sent is %+v", sent)
		}
		sidecarViewSettle()
		if files.fileCount() != 0 || len(files.kept()) != 0 {
			t.Errorf("%d files and %d drafts stay", files.fileCount(), len(files.kept()))
		}
	})
}

// A file that is taken off, or whose message is thrown away, is not kept, also while it is still being copied.
func TestMailAttachTakenOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		compose.act(func() { compose.AttachFile("a.pdf", "/a") }, func() { compose.AttachFile("b.pdf", "/bb") })
		snapshot := compose.rest()
		if text := testMailAttached(snapshot); text != "a.pdf document PDF 2, b.pdf document PDF 3" || files.fileCount() != 2 {
			t.Fatalf("two files are %s", text)
		}
		snapshot = compose.act(func() { compose.RemoveFile(snapshot.Files.getAll()[0].Id) })
		if text := testMailAttached(snapshot); text != "b.pdf document PDF 3" || files.fileCount() != 1 || len(files.kept()[0].Files) != 1 {
			t.Errorf("one is left: %s, %d are kept", text, files.fileCount())
		}
		hold := make(chan struct{})
		files.do(func() { files.hold = hold })
		snapshot = compose.act(func() { compose.AttachFile("c.pdf", "/c") })
		reading := snapshot.Files.getAll()[1]
		snapshot = compose.act(func() { compose.RemoveFile(reading.Id) })
		if text := testMailAttached(snapshot); text != "b.pdf document PDF 3" || !snapshot.CanSend {
			t.Errorf("a copy that was ended: %s", text)
		}
		compose.act(func() { compose.AttachFile("d.pdf", "/d") }, compose.Discard)
		sidecarViewSettle()
		if files.fileCount() != 0 || len(files.kept()) != 0 {
			t.Errorf("%d files and %d drafts stay", files.fileCount(), len(files.kept()))
		}
	})
}

// One file too many, or too large, says so by its name, and the next good one clears it. A file that cannot be read is
// said alike.
func TestMailAttachRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		compose.settings.Limits.FileMaxCount = 1
		for want, err := range map[string]error{SidecarMailAttachTooLarge: errSidecarMailFilesTooLarge, SidecarMailAttachFailed: os.ErrPermission} {
			files.do(func() { files.attachErr = err })
			snapshot := compose.act(func() { compose.AttachFile("a.pdf", "/a") })
			if snapshot.AttachErrorId != want || snapshot.AttachErrorName != "a.pdf" || snapshot.Files.Len() != 0 || !snapshot.CanSend {
				t.Errorf("%v says %q of %q", err, snapshot.AttachErrorId, snapshot.AttachErrorName)
			}
		}
		files.do(func() { files.attachErr = nil })
		if snapshot := compose.act(func() { compose.AttachFile("a.pdf", "/a") }); snapshot.AttachErrorId != "" || snapshot.Files.Len() != 1 {
			t.Errorf("a good one says %q", snapshot.AttachErrorId)
		}
		if snapshot := compose.act(func() { compose.AttachFile("b.pdf", "/b") }); snapshot.AttachErrorId != SidecarMailAttachTooMany || snapshot.AttachErrorName != "b.pdf" || files.fileCount() != 1 {
			t.Errorf("one more says %q", snapshot.AttachErrorId)
		}
	})
}

// A file that is copied while the system's own dialog hides the screen joins the message, and a device that is paired
// with the one that has the mail takes files alike.
func TestMailAttachHiddenAndPaired(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		hold := make(chan struct{})
		files.do(func() { files.hold = hold })
		compose.act(func() { compose.AttachFile("a.pdf", "/a") }, compose.Stop)
		close(hold)
		sidecarViewSettle()
		if kept := files.kept(); len(kept) != 1 || len(kept[0].Files) != 1 {
			t.Fatalf("the hidden screen kept %d drafts", len(kept))
		}
		if text := testMailAttached(compose.act(compose.Start)); text != "a.pdf document PDF 2" {
			t.Errorf("the screen comes back with %q", text)
		}

		paired := &testMailFiles{testMailDrafts: newTestMailDrafts(), files: map[string]string{}}
		paired.book.place = &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "Home Mac", receiverOnline: true}
		outbox := newSidecarMailOutbox(ctx, paired, defaultSidecarMailOutboxSettings())
		outbox.attach(paired)
		there := newTestMailComposeFrom(t, ctx, paired, paired.testMailPost, newSidecarMailDesk(ctx, paired, defaultSidecarMailDeskSettings()), outbox)
		// an app attaches once a snapshot says CanAttach, which takes the form
		if snapshot := there.act(there.Start, func() { there.Write(testMailSam) }); !snapshot.CanAttach {
			t.Fatalf("a paired device takes no file: %+v", snapshot)
		}
		snapshot := there.act(func() { there.AttachFile("a.pdf", "/a") })
		if !snapshot.CanAttach || testMailAttached(snapshot) != "a.pdf document PDF 2" || paired.fileCount() != 1 {
			t.Errorf("a paired device says %+v", snapshot)
		}
	})
}

// A file that is still being copied as the screen closes, or as the app ends without a word, is not in the message, and
// the draft says so: nothing sends it until the person took the file's name off or attached it again.
func TestMailAttachCutShort(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		files.do(func() { files.hold = make(chan struct{}) })
		compose.act(compose.typeIn(sidecarMailFieldText, "The lease is attached"))
		compose.act(func() {
			compose.AttachFile("lease.pdf", "/lease")
			compose.AttachFile("plan.pdf", "/plan")
		})
		if kept := files.kept(); len(kept) != 1 || strings.Join(kept[0].MissingFiles, " ") != "lease.pdf plan.pdf" || len(kept[0].Files) != 0 {
			t.Fatalf("while they are copied the device has %d drafts", len(kept))
		}
		outbox, key := compose.outbox, compose.rest().Key
		compose.Close()
		sidecarViewSettle()
		files.do(func() { files.hold = nil })
		send := outbox.current().find(key)
		if send == nil || send.state() != SidecarMailOutboxDraft || send.open || files.fileCount() != 0 {
			t.Fatalf("the closed screen leaves %+v", send)
		}

		// whoever asks, and with the approval's own send chosen
		for _, finishOnApproval := range []bool{false, true} {
			outbox.send(send, send.form.draft(defaultSidecarMailComposeLimits()), finishOnApproval, func() {})
			sidecarViewSettle()
		}
		if held := outbox.current().find(key); files.sending() != 0 || held.state() != SidecarMailOutboxDraft {
			t.Fatalf("%d are sent, and it is %s", files.sending(), held.state())
		}

		again := newTestMailComposeFrom(t, ctx, files, files.testMailPost, compose.desk, outbox)
		snapshot := again.act(again.Start, func() { again.Continue(key) })
		if text := testMailAttached(snapshot); text != "lease.pdf missing, plan.pdf missing" || snapshot.CanSend || !snapshot.CanAttach {
			t.Fatalf("it opens with %s, can send %t", text, snapshot.CanSend)
		}
		// a press of Send, and a second
		again.act(again.Send)
		again.act(again.Send)
		if files.sending() != 0 {
			t.Fatal("it is sent without its files")
		}
		// two taps on one row take one off
		first := snapshot.Files.Get(0).Id
		snapshot = again.act(func() { again.RemoveFile(first) }, func() { again.RemoveFile(first) })
		if text := testMailAttached(snapshot); text != "plan.pdf missing" || snapshot.CanSend {
			t.Errorf("one taken off leaves %s, can send %t", text, snapshot.CanSend)
		}
		snapshot = again.act(func() { again.AttachFile("plan.pdf", "/plan") })
		if text := testMailAttached(snapshot); text != "plan.pdf document PDF 5" || !snapshot.CanSend {
			t.Errorf("attached again it has %s, can send %t", text, snapshot.CanSend)
		}
		if kept := files.kept(); len(kept) != 1 || len(kept[0].MissingFiles) != 0 || len(kept[0].Files) != 1 {
			t.Errorf("the device has %+v", kept)
		}
		again.act(again.Send)
		if sent := files.answer(t, nil).draft; len(sent.files) != 1 {
			t.Errorf("it is sent with %d files", len(sent.files))
		}
	})
}

// A file that could not be copied while the screen was hidden is missing as it comes back, since nobody read why. A
// message that has nothing but such a file stays too.
func TestMailAttachFailsHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files := &testMailFiles{testMailDrafts: newTestMailDrafts(), files: map[string]string{}}
		outbox := newSidecarMailOutbox(ctx, files, defaultSidecarMailOutboxSettings())
		outbox.attach(files)
		outbox.follow(func() {})
		compose := newTestMailComposeFrom(t, ctx, files, files.testMailPost, newSidecarMailDesk(ctx, files, defaultSidecarMailDeskSettings()), outbox)
		compose.act(compose.Start, func() { compose.Write(testMailSam) })
		hold := make(chan struct{})
		files.do(func() { files.hold, files.attachErr = hold, os.ErrPermission })
		compose.act(func() { compose.AttachFile("a.pdf", "/a") }, compose.Stop)
		close(hold)
		sidecarViewSettle()
		if kept := files.kept(); len(kept) != 1 || strings.Join(kept[0].MissingFiles, " ") != "a.pdf" {
			t.Fatalf("the hidden screen kept %d drafts", len(kept))
		}
		snapshot := compose.act(compose.Start)
		if text := testMailAttached(snapshot); text != "a.pdf missing" || snapshot.AttachErrorId != "" || snapshot.CanSend {
			t.Errorf("it comes back with %s and %q", text, snapshot.AttachErrorId)
		}
		// taken off, there is nothing to keep
		compose.act(func() { compose.RemoveFile(snapshot.Files.Get(0).Id) })
		compose.act(compose.Stop)
		if kept := files.kept(); len(kept) != 0 || len(outbox.current().sends) != 0 {
			t.Errorf("an empty message leaves %d drafts and %d in the Outbox", len(kept), len(outbox.current().sends))
		}
	})
}

// A copy that the app made is gone once it is attached, and where it is refused, taken off, or the screen closes. The
// person's own file stays.
func TestMailAttachCopy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		compose.rest()
		copied := func(name string) string {
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte("lease"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}
		gone := func(path string) bool {
			_, err := os.Stat(path)
			return errors.Is(err, os.ErrNotExist)
		}
		own, first := copied("own.pdf"), copied("first.pdf")
		snapshot := compose.act(func() {
			compose.AttachFile("own.pdf", own)
			compose.AttachCopy("first.pdf", first)
		})
		if snapshot.Files.Len() != 2 || gone(own) || !gone(first) {
			t.Errorf("attached: %s, own gone %t, copy gone %t", testMailAttached(snapshot), gone(own), gone(first))
		}
		hold := make(chan struct{})
		files.do(func() { files.hold = hold })
		second := copied("second.pdf")
		snapshot = compose.act(func() { compose.AttachCopy("second.pdf", second) })
		if gone(second) {
			t.Error("a copy goes before it is read")
		}
		for _, file := range snapshot.Files.getAll() {
			if file.Reading {
				compose.act(func() { compose.RemoveFile(file.Id) })
			}
		}
		close(hold)
		if snapshot = compose.act(); !gone(second) || snapshot.Files.Len() != 2 {
			t.Errorf("taken off: %s, copy gone %t", testMailAttached(snapshot), gone(second))
		}
		compose.Close()
		sidecarViewSettle()
		late := copied("late.pdf")
		compose.AttachCopy("late.pdf", late)
		sidecarViewSettle()
		if !gone(late) || gone(own) {
			t.Errorf("after the screen closed: copy gone %t, own gone %t", gone(late), gone(own))
		}
	})
}

// A file that the app itself copies first is a row before its copy is there, so no message goes without it, and one that
// closes before says that it is missing. The copy goes wherever it comes too late.
func TestMailAttachExpected(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailFiles(t, ctx)
		copied := func(name string) string {
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte("lease"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}
		gone := func(path string) bool {
			_, err := os.Stat(path)
			return errors.Is(err, os.ErrNotExist)
		}
		ids := map[string]string{}
		snapshot := compose.act(func() {
			for _, name := range []string{"lease.pdf", "plan.pdf", "cloud.pdf"} {
				ids[name] = compose.ExpectCopy(name)
			}
		})
		if text := testMailAttached(snapshot); text != "lease.pdf reading, plan.pdf reading, cloud.pdf reading" || snapshot.CanSend || snapshot.Files.Get(1).Id != ids["plan.pdf"] {
			t.Fatalf("before the copies it has %s, can send %t", text, snapshot.CanSend)
		}
		if kept := files.kept(); len(kept) != 1 || strings.Join(kept[0].MissingFiles, " ") != "lease.pdf plan.pdf cloud.pdf" {
			t.Fatalf("before the copies the device has %d drafts", len(kept))
		}

		// one is there, one is taken off while the app copies it, one the app can't make
		lease, plan := copied("lease.pdf"), copied("plan.pdf")
		compose.act(func() { compose.RemoveFile(ids["plan.pdf"]) })
		snapshot = compose.act(func() {
			compose.AttachExpected(ids["lease.pdf"], lease)
			compose.AttachExpected(ids["plan.pdf"], plan)
			compose.AttachExpected(ids["cloud.pdf"], "")
		})
		if snapshot.Files.Len() != 1 || snapshot.Files.Get(0).Name != "lease.pdf" || snapshot.Files.Get(0).Reading || !gone(lease) || !gone(plan) ||
			snapshot.AttachErrorId != SidecarMailAttachFailed || snapshot.AttachErrorName != "cloud.pdf" || !snapshot.CanSend {
			t.Fatalf("then it has %s, %q of %q, can send %t", testMailAttached(snapshot), snapshot.AttachErrorId, snapshot.AttachErrorName, snapshot.CanSend)
		}
		// a row takes one copy
		again := copied("lease.pdf")
		if snapshot = compose.act(func() { compose.AttachExpected(ids["lease.pdf"], again) }); snapshot.Files.Len() != 1 || !gone(again) {
			t.Errorf("a second copy leaves %s", testMailAttached(snapshot))
		}

		// the message closes while the app still copies
		late := ""
		compose.act(func() { late = compose.ExpectCopy("cloud.pdf") })
		outbox, key := compose.outbox, compose.rest().Key
		compose.Close()
		sidecarViewSettle()
		cloud := copied("cloud.pdf")
		compose.AttachExpected(late, cloud)
		sidecarViewSettle()
		if !gone(cloud) {
			t.Error("a copy that came too late stays")
		}
		next := newTestMailComposeFrom(t, ctx, files, files.testMailPost, compose.desk, outbox)
		snapshot = next.act(next.Start, func() { next.Continue(key) })
		if text := testMailAttached(snapshot); text != "lease.pdf document PDF "+fmt.Sprint(len(lease))+", cloud.pdf missing" || snapshot.CanSend {
			t.Errorf("it opens with %s, can send %t", text, snapshot.CanSend)
		}

		// a message that takes no more says so, and the copy goes
		limit := next.settings.Limits.FileMaxCount
		snapshot = next.act(func() {
			for range limit {
				late = next.ExpectCopy("more.pdf")
			}
		})
		more := copied("more.pdf")
		if snapshot = next.act(func() { next.AttachExpected(late, more) }); snapshot.AttachErrorId != SidecarMailAttachTooMany || int64(snapshot.Files.Len()) != int64(limit) || !gone(more) {
			t.Errorf("past %d files it has %d, %q", limit, snapshot.Files.Len(), snapshot.AttachErrorId)
		}
	})
}

// The screen says the core's own bounds.
func TestMailAttachLimitsAreTheCores(t *testing.T) {
	limits, core := defaultSidecarMailComposeLimits(), sidecar.DefaultMailDraftSettings()
	if limits.FileMaxCount != core.FileMaxCount || limits.FilesMaxByteCount != core.FilesMaxByteCount {
		t.Errorf("the screen says %d files of %d bytes, and the core takes %d of %d", limits.FileMaxCount, limits.FilesMaxByteCount, core.FileMaxCount, core.FilesMaxByteCount)
	}
}

// A file goes to the daemon in parts that make it whole, and into the send by its draft; one it does not take says why,
// and nothing but a plain file is read.
func TestMailAttachThroughTheDaemon(t *testing.T) {
	whole := bytes.Repeat([]byte("ab"), sidecarControlMailAttachPartByteCount/2+3)
	path := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(path, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	draftId, fileId := sidecar.NewId(), sidecar.NewId()
	var got []byte
	uploads := map[sidecar.Id]bool{}
	calls := []string{}
	reason := ""
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		answer := `{}`
		switch method {
		case sidecarControlMethodMailAttachFile:
			part := params.(*sidecarControlMailAttachParams)
			if *part.DraftId != draftId || part.Offset != int64(len(got)) || part.Name != "lease.pdf" {
				t.Errorf("a part from %d after %d bytes", part.Offset, len(got))
			}
			uploads[*part.Upload] = true
			got = append(got, part.Data...)
			if reason != "" {
				answer = `{"reason":"` + reason + `"}`
			} else if part.Last {
				answer = `{"file":{"id":"` + fileId.String() + `","name":"lease.pdf","type":"application/pdf","byte_count":` + fmt.Sprint(len(got)) + `}}`
			}
		case sidecarControlMethodMailSend:
			encoded, _ := json.Marshal(params)
			calls = append(calls, string(encoded))
			answer = `{"send_id":"` + fileId.String() + `"}`
		default:
			encoded, _ := json.Marshal(params)
			calls = append(calls, method+" "+string(encoded))
		}
		return json.Unmarshal([]byte(answer), reply)
	}}}
	ctx := t.Context()
	open := func() io.Reader { return bytes.NewReader(whole) }
	file, err := backend.attachFile(ctx, draftId, "lease.pdf", open())
	if err != nil || file.Id != fileId || !bytes.Equal(got, whole) || len(uploads) != 1 {
		t.Fatalf("it attached %+v of %d bytes: %v", file, len(got), err)
	}
	// the length of whole parts ends with an empty one, and so does an empty file
	for _, length := range []int{sidecarControlMailAttachPartByteCount, 0} {
		got = nil
		if file, err := backend.attachFile(ctx, draftId, "lease.pdf", bytes.NewReader(whole[:length])); err != nil || file.ByteCount != int64(length) {
			t.Errorf("a file of %d bytes: %+v, %v", length, file, err)
		}
	}
	got, reason = nil, sidecarControlMailAttachTooLarge
	if _, err := backend.attachFile(ctx, draftId, "lease.pdf", open()); !errors.Is(err, sidecar.ErrMailDraftFilesTooLarge) || len(got) != sidecarControlMailAttachPartByteCount {
		t.Errorf("a file it does not take: %v after %d bytes", err, len(got))
	}
	if _, err := backend.send(ctx, sidecarDraftOf(&sidecarDeskDraft{from: testMailSam, key: draftId.String(), files: []*sidecar.MailDraftFile{file}})); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.send(ctx, sidecarDraftOf(&sidecarDeskDraft{from: testMailSam, key: draftId.String()})); err != nil {
		t.Fatal(err)
	}
	if err := backend.detachFile(ctx, draftId, fileId); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || !strings.Contains(calls[0], `"draft_id":"`+draftId.String()+`","files":[{"id":"`+fileId.String()+`"`) ||
		strings.Contains(calls[1], "draft_id") || calls[2] != `mail.detach_file {"network":"a-network","draft_id":"`+draftId.String()+`","file":"`+fileId.String()+`"}` {
		t.Errorf("the daemon was called with %q", calls)
	}
	if code := sidecarMailCodeOf(&sidecarControlError{Message: "mail.send: " + sidecar.ErrMailDraftFileAbsent.Error()}); code != SidecarMailErrorFiles {
		t.Errorf("a file that is gone reads as %q", code)
	}
	if sidecarMailMayHaveSent(&sidecarMailRefusal{code: SidecarMailErrorFiles}) {
		t.Error("a message without its files may have gone")
	}
	if chosen, err := (&sidecarMailOwnerSource{}).openChosen(path); err != nil {
		t.Error(err)
	} else {
		chosen.Close()
	}
	for _, place := range []string{t.TempDir(), filepath.Join(t.TempDir(), "none")} {
		if _, err := (&sidecarMailOwnerSource{}).openChosen(place); err == nil {
			t.Errorf("%s was opened", place)
		}
	}
}

// A device that keeps no draft and has a message's files in memory, as ur.io's page.
type testMailPageFiles struct {
	*testMailPost
	files *testMailFiles
	// the picked files that nobody removed
	picked map[string]bool
}

func (self *testMailPageFiles) attachFile(ctx context.Context, key string, name string, path string) (*sidecar.MailDraftFile, error) {
	return self.files.attachFile(ctx, key, name, path)
}

func (self *testMailPageFiles) detachFile(ctx context.Context, key string, id sidecar.Id) error {
	return self.files.detachFile(ctx, key, id)
}

func (self *testMailPageFiles) dropDraft(ctx context.Context, key string) error {
	return self.files.dropDraft(ctx, key)
}

func (self *testMailPageFiles) claimCopy(path string) {}

func (self *testMailPageFiles) removeCopy(path string) {
	self.lock.Lock()
	defer self.lock.Unlock()
	delete(self.picked, path)
}

// Where no draft is kept, a message that went or was discarded still takes its files along, and a picked file goes by
// the source's own way and not from a disk.
func TestMailAttachWhereNoDraftIsKept(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files := &testMailFiles{testMailDrafts: newTestMailDrafts(), files: map[string]string{}}
		page := &testMailPageFiles{testMailPost: files.testMailPost, files: files, picked: map[string]bool{}}
		outbox := newSidecarMailOutbox(ctx, page, defaultSidecarMailOutboxSettings())
		outbox.attach(page)
		outbox.follow(func() {})
		sidecarViewSettle()
		if _, keeps := any(page).(sidecarMailDraftSource); keeps {
			t.Fatal("the page keeps drafts")
		}
		for _, end := range []string{"discard", "send"} {
			compose := newTestMailComposeFrom(t, ctx, page, files.testMailPost, newSidecarMailDesk(ctx, page, defaultSidecarMailDeskSettings()), outbox)
			compose.act(compose.Start, func() { compose.Write(testMailSam) })
			compose.act(compose.typeIn(sidecarMailFieldTo, "someone@plain.example"))
			page.do(func() { page.picked["page-file-1"] = true })
			id := ""
			compose.act(func() { id = compose.ExpectCopy("lease.pdf") })
			snapshot := compose.act(func() { compose.AttachExpected(id, "page-file-1") })
			if text := testMailAttached(snapshot); text != "lease.pdf document PDF 11" || files.fileCount() != 1 || len(page.picked) != 0 {
				t.Fatalf("%s: it has %s, %d files, %d picked", end, text, files.fileCount(), len(page.picked))
			}
			if end == "send" {
				compose.act(compose.Send)
				files.answer(t, nil)
			} else {
				compose.act(compose.Discard)
			}
			sidecarViewSettle()
			if files.fileCount() != 0 {
				t.Errorf("%s leaves %d files", end, files.fileCount())
			}
			compose.Close()
		}
	})
}
