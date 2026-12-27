//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Git outside URnetwork, over a source that stands in.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testGitAddress = "git@git.example:ada/notes.git"
	testGitName    = "git.example/ada/notes"
	testGitPin     = "SHA256:shown"
)

// Answers each call after a second: next's answers in order, then a done one.
type testGitSource struct {
	stateLock sync.Mutex
	reading   *sidecarGitReading
	readErr   error
	reads     int
	calls     []string
	next      []testGitAnswer
	// where the offered address stands, and what making it answers
	addressId  string
	addressErr error
	// the bytes a key was brought with, and what it was given
	brought [][]byte
	read    []string
	// who follows, nil for nobody
	changed func()
}

type testGitAnswer struct {
	end *sidecarGitEnd
	err error
}

func (self *testGitSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testGitSource) follow(changed func()) Sub {
	self.set(func() { self.changed = changed })
	return newSub(func() { self.set(func() { self.changed = nil }) })
}

func (self *testGitSource) git(ctx context.Context) (reading *sidecarGitReading, err error) {
	self.set(func() {
		self.reads += 1
		reading, err = self.reading, self.readErr
	})
	return
}

func (self *testGitSource) answer(ctx context.Context, format string, args ...any) (*sidecarGitEnd, error) {
	self.set(func() { self.calls = append(self.calls, fmt.Sprintf(format, args...)) })
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	answer := testGitAnswer{end: &sidecarGitEnd{}}
	self.set(func() {
		if 0 < len(self.next) {
			answer = self.next[0]
			self.next = self.next[1:]
		}
	})
	return answer.end, answer.err
}

func (self *testGitSource) setPerson(ctx context.Context, person *SidecarGitPerson) (*sidecarGitEnd, error) {
	return self.answer(ctx, "person %s <%s>", person.Name, person.Email)
}

func (self *testGitSource) address(ctx context.Context, email string) (addressId string, err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return "", err
	}
	self.set(func() { addressId, err = self.addressId, self.addressErr })
	return
}

func (self *testGitSource) makeAddress(ctx context.Context, email string) (err error) {
	self.set(func() {
		self.calls = append(self.calls, "make "+email)
		if err = self.addressErr; err == nil {
			self.addressId = SidecarGitAddressThere
		}
	})
	return
}

func (self *testGitSource) saveKey(ctx context.Context, replacesKey string, name string, private []byte, passphrase []byte) (*sidecarGitEnd, error) {
	self.set(func() {
		self.brought = append(self.brought, private, passphrase)
		self.read = append(self.read, string(private), string(passphrase))
	})
	return self.answer(ctx, "key %q %q made %t", replacesKey, name, private == nil)
}

func (self *testGitSource) removeKey(ctx context.Context, key string) (*sidecarGitEnd, error) {
	return self.answer(ctx, "remove key %s", key)
}

func (self *testGitSource) checkHost(ctx context.Context, text string, ownConnection bool) (*sidecarGitEnd, error) {
	return self.answer(ctx, "check %s own %t", text, ownConnection)
}

func (self *testGitSource) confirmHost(ctx context.Context, text string, shown *SidecarGitFingerprint, ownConnection bool) (*sidecarGitEnd, error) {
	return self.answer(ctx, "confirm %s %s own %t", text, shown.Text, ownConnection)
}

func (self *testGitSource) removeHost(ctx context.Context, name string) (*sidecarGitEnd, error) {
	return self.answer(ctx, "remove host %s", name)
}

func (self *testGitSource) allowRepository(ctx context.Context, text string, key string) (*sidecarGitEnd, error) {
	return self.answer(ctx, "allow %s with %q", text, key)
}

func (self *testGitSource) setRepositoryCloud(ctx context.Context, address string, allowed bool) (*sidecarGitEnd, error) {
	return self.answer(ctx, "cloud %s %t", address, allowed)
}

func (self *testGitSource) removeRepository(ctx context.Context, name string) (*sidecarGitEnd, error) {
	return self.answer(ctx, "remove repository %s", name)
}

type testGitPage struct {
	*SidecarGitViewController
	source *testGitSource
	member *testShownMember
	app    *sidecarTestApp[SidecarGitSnapshot]
}

func (self *testGitPage) GitViewChanged() {
	self.app.changed()
}

func (self *testGitPage) settled() *SidecarGitSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

// The calls made since this was asked last.
func (self *testGitPage) calls() (calls []string) {
	self.source.set(func() { calls, self.source.calls = self.source.calls, nil })
	return
}

// What the source answers next, one end for each call.
func (self *testGitPage) answers(ends ...*sidecarGitEnd) {
	self.source.set(func() {
		for _, end := range ends {
			self.source.next = append(self.source.next, testGitAnswer{end: end})
		}
	})
}

func testGitPageShown(t *testing.T, reading *sidecarGitReading, test func(t *testing.T, page *testGitPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testGitPage{source: &testGitSource{reading: reading}, member: &testShownMember{}}
		page.SidecarGitViewController = newSidecarGitViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings())
		page.app = &sidecarTestApp[SidecarGitSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarGitSnapshot) int64 { return snapshot.Version },
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func testGitKey(key string, change func(key *SidecarGitKey)) *SidecarGitKey {
	held := &SidecarGitKey{
		Key: key, Name: "name of " + key, PublicLine: "ssh-ed25519 AAAA " + key, Fingerprint: &SidecarGitFingerprint{TypeName: "Ed25519", Text: "SHA256:" + key},
		Here: true, FormerDeviceNames: NewStringList(), RepositoryNames: NewStringList(), HostNames: NewStringList(),
	}
	if change != nil {
		change(held)
	}
	return held
}

func testGitReading(change func(reading *sidecarGitReading)) *sidecarGitReading {
	reading := &sidecarGitReading{
		canChange: true,
		suggested: &SidecarGitPerson{Name: "ada", Email: "git@ada.users.example"},
		hosts:     []*SidecarGitHost{{Name: "known.example", Known: true, KeysPageUrl: "https://known.example/keys"}},
	}
	if change != nil {
		change(reading)
	}
	return reading
}

func testGitRefused(refusalId string) *sidecarGitEnd {
	return &sidecarGitEnd{refusalId: refusalId, repositoryName: testGitName, hostName: "git.example"}
}

func testGitChecked(stateId string) *sidecarGitEnd {
	return &sidecarGitEnd{
		repositoryName: testGitName, hostName: "git.example",
		check: &sidecarGitCheck{stateId: stateId, shown: &SidecarGitFingerprint{TypeName: "Ed25519", Text: testGitPin, kind: "ssh-ed25519"}},
	}
}

func testGitDone(reading *sidecarGitReading) *sidecarGitEnd {
	return &sidecarGitEnd{repositoryName: testGitName, hostName: "git.example", reading: reading}
}

// The name is offered, asked for once a repository is on the list, and saved.
func TestSidecarGitPersonIsAskedFor(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		shown := page.settled()
		connect.AssertEqual(t, shown.Read.State, SidecarReadContent)
		connect.AssertEqual(t, shown.Person == nil && shown.Suggested.Email == "git@ada.users.example", true)
		connect.AssertEqual(t, shown.AskPersonId, SidecarGitAskPersonNone)

		// this device tells of its changes: a yes to a repository in Bot, then a
		// commit that wants the name
		for _, wanted := range []bool{false, true} {
			var changed func()
			page.source.set(func() {
				page.source.reading = testGitReading(func(reading *sidecarGitReading) {
					reading.repositories = []*SidecarGitRepository{{Name: testGitName}}
					reading.personWanted = wanted
				})
				changed = page.source.changed
			})
			changed()
			want := SidecarGitAskPersonRepository
			if wanted {
				want = SidecarGitAskPersonCommit
			}
			connect.AssertEqual(t, page.settled().AskPersonId, want)
		}

		page.answers(&sidecarGitEnd{refusalId: SidecarGitRefusedName})
		page.SetPerson(" ada ", "nobody", false)
		shown = page.settled()
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeRefused)
		connect.AssertEqual(t, shown.RefusalId, SidecarGitRefusedName)

		page.answers(testGitDone(testGitReading(func(reading *sidecarGitReading) {
			reading.repositories = []*SidecarGitRepository{{Name: testGitName}}
			reading.person = &SidecarGitPerson{Name: "ada", Email: "git@ada.users.example"}
			reading.personWanted = true
		})))
		reads := page.source.reads
		page.SetPerson(" ada ", " git@ada.users.example ", false)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().ActId, SidecarGitActSetPerson)
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{"person ada <nobody>", "person ada <git@ada.users.example>"})
		connect.AssertEqual(t, shown.ActId, SidecarGitActNone)
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticePersonSaved)
		connect.AssertEqual(t, shown.RefusalId, SidecarGitRefusedNone)
		connect.AssertEqual(t, shown.AskPersonId, SidecarGitAskPersonNone)
		// the answer had the page, so it isn't read again
		connect.AssertEqual(t, page.source.reads, reads)

		page.DismissNotice()
		connect.AssertEqual(t, page.settled().NoticeId, SidecarGitNoticeNone)
	})
}

// The offered address is made with the name where the person wants that and it is
// free, and never another. The name stands where it couldn't be made.
func TestSidecarGitMakesTheAddress(t *testing.T) {
	offered := "git@ada.users.example"
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		connect.AssertEqual(t, page.settled().AddressId, SidecarGitAddressUnknown)
		page.SetPerson("ada", offered, true)
		page.settled()
		// it isn't known to be free
		connect.AssertEqual(t, page.calls(), []string{"person ada <" + offered + ">"})

		page.source.set(func() { page.source.addressId = SidecarGitAddressFree })
		page.Refresh()
		connect.AssertEqual(t, page.settled().AddressId, SidecarGitAddressFree)
		page.SetPerson("ada", "ada@other.example", true)
		page.settled()
		page.SetPerson("ada", offered, false)
		page.settled()
		page.answers(&sidecarGitEnd{refusalId: SidecarGitRefusedName})
		page.SetPerson("ada", offered, true)
		page.settled()
		connect.AssertEqual(t, page.calls(), []string{"person ada <ada@other.example>", "person ada <" + offered + ">", "person ada <" + offered + ">"})

		page.source.set(func() { page.source.addressErr = errors.New("no") })
		page.SetPerson("ada", offered, true)
		shown := page.settled()
		connect.AssertEqual(t, page.calls(), []string{"person ada <" + offered + ">", "make " + offered})
		connect.AssertEqual(t, shown.NoticeId+" "+shown.RefusalId, SidecarGitNoticePersonNoAddress+" ")

		page.source.set(func() { page.source.addressErr = nil })
		page.SetPerson("ada", offered, true)
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{"person ada <" + offered + ">", "make " + offered})
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticePersonSaved)
		connect.AssertEqual(t, shown.AddressId, SidecarGitAddressThere)

		// the person has another address: nothing is said of the offered one
		page.source.set(func() {
			page.source.reading = testGitReading(func(reading *sidecarGitReading) {
				reading.person = &SidecarGitPerson{Name: "ada", Email: "ada@other.example"}
			})
		})
		page.Refresh()
		connect.AssertEqual(t, page.settled().AddressId, SidecarGitAddressUnknown)
	})
}

// A first repository on a host nobody confirmed, by a port that needs this
// device's own connection, and with no key: one question after the other, and
// nothing is on the list before the last.
func TestSidecarGitRepositoryAsksOnItsWay(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		page.answers(testGitRefused(SidecarGitRefusedHostUnknown), testGitRefused(SidecarGitRefusedOwnConnection))
		page.AddRepository(" "+testGitAddress+" ", "")
		shown := page.settled()
		connect.AssertEqual(t, page.calls(), []string{fmt.Sprintf("allow %s with \"\"", testGitAddress), fmt.Sprintf("check %s own false", testGitAddress)})
		connect.AssertEqual(t, *shown.Ask, SidecarGitAsk{Id: SidecarGitAskOwnConnection, HostName: "git.example", RepositoryName: testGitName})
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeNone)

		// an answer to another question, or for another host, is none
		page.ConfirmHost(testGitPin)
		page.AllowOwnConnection("other.example")
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)

		page.answers(testGitChecked(sidecarGitHostNew))
		page.AllowOwnConnection("git.example")
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{fmt.Sprintf("check %s own true", testGitAddress)})
		connect.AssertEqual(t, shown.Ask.Id, SidecarGitAskHostKey)
		connect.AssertEqual(t, shown.Ask.Fingerprint.Text, testGitPin)

		// the person looks it up elsewhere: the question stands
		page.Stop()
		page.settled()
		page.Start()
		connect.AssertEqual(t, page.settled().Ask.Id, SidecarGitAskHostKey)
		page.ConfirmHost("SHA256:another")
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)

		page.answers(testGitDone(nil), testGitRefused(SidecarGitRefusedNoKey))
		page.ConfirmHost(testGitPin)
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{
			fmt.Sprintf("confirm %s %s own true", testGitAddress, testGitPin), fmt.Sprintf("allow %s with \"\"", testGitAddress),
		})
		connect.AssertEqual(t, shown.Ask.Id, SidecarGitAskNoKey)

		made := testGitReading(func(reading *sidecarGitReading) { reading.keys = []*SidecarGitKey{testGitKey("k1", nil)} })
		page.answers(&sidecarGitEnd{key: "k1", reading: made}, testGitDone(made))
		page.MakeKey("", " ")
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{`key "" "URnetwork" made true`, fmt.Sprintf("allow %s with \"k1\"", testGitAddress)})
		connect.AssertEqual(t, shown.Ask == nil, true)
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeRepositoryAdded)
		connect.AssertEqual(t, shown.NoticeName, testGitName)
		connect.AssertEqual(t, shown.NoticeHostName, "git.example")
		connect.AssertEqual(t, shown.NewKey.PublicLine, "ssh-ed25519 AAAA k1")
	})
}

// A host that is confirmed on the way and refused all the same isn't asked about
// for ever.
func TestSidecarGitRepositoryAsksOnce(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		page.answers(testGitRefused(SidecarGitRefusedHostUnknown), testGitChecked(sidecarGitHostKnown), testGitRefused(SidecarGitRefusedHostUnknown))
		page.AddRepository(testGitAddress, "")
		shown := page.settled()
		connect.AssertEqual(t, len(page.calls()), 3)
		connect.AssertEqual(t, shown.Ask == nil, true)
		connect.AssertEqual(t, shown.RefusalId, SidecarGitRefusedHostUnknown)
		connect.AssertEqual(t, shown.NoticeName, testGitName)
	})
}

// Several keys: the person says which, and one that can't be read is no answer.
func TestSidecarGitRepositoryAsksForTheKey(t *testing.T) {
	held := testGitReading(func(reading *sidecarGitReading) {
		reading.keys = []*SidecarGitKey{testGitKey("k1", nil), testGitKey("k2", nil), testGitKey("k3", func(key *SidecarGitKey) { key.Unread = true })}
	})
	testGitPageShown(t, held, func(t *testing.T, page *testGitPage) {
		page.answers(testGitRefused(SidecarGitRefusedWhichKey))
		page.AddRepository(testGitAddress, "")
		connect.AssertEqual(t, page.settled().Ask.Id, SidecarGitAskKey)
		page.calls()
		page.ChooseKey("k3")
		page.ChooseKey("k4")
		page.ChooseKey("k2")
		shown := page.settled()
		connect.AssertEqual(t, page.calls(), []string{fmt.Sprintf("allow %s with \"k2\"", testGitAddress)})
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeRepositoryAdded)
		// its host has had that key
		connect.AssertEqual(t, shown.NewKey == nil, true)

		page.answers(testGitRefused(SidecarGitRefusedWhichKey))
		page.AddRepository(testGitAddress, "")
		page.settled()
		page.CancelAsk()
		shown = page.settled()
		connect.AssertEqual(t, shown.Ask == nil && shown.NoticeId == SidecarGitNoticeNone, true)
		page.calls()
		page.ChooseKey("k1")
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)
	})
}

// A host alone: a new one, one that is there, one that shows another key, which
// nothing here passes, and one whose key stands while its port is asked for.
func TestSidecarGitHostIsAdded(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		page.answers(testGitChecked(sidecarGitHostNew))
		page.AddHost("git.example")
		shown := page.settled()
		connect.AssertEqual(t, shown.Ask.Id, SidecarGitAskHostKey)
		connect.AssertEqual(t, shown.Ask.RepositoryName, "")
		page.ConfirmHost(testGitPin)
		shown = page.settled()
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeHostAdded)
		connect.AssertEqual(t, shown.NoticeName, "git.example")
		connect.AssertEqual(t, page.calls(), []string{"check git.example own false", "confirm git.example " + testGitPin + " own false"})

		page.answers(testGitChecked(sidecarGitHostConfirmed))
		page.AddHost("git.example")
		connect.AssertEqual(t, page.settled().NoticeId, SidecarGitNoticeHostIsThere)

		page.answers(testGitChecked(sidecarGitHostChanged))
		page.AddHost("git.example")
		shown = page.settled()
		connect.AssertEqual(t, shown.RefusalId, SidecarGitRefusedHostChanged)
		connect.AssertEqual(t, shown.NoticeFingerprint.Text, testGitPin)
		connect.AssertEqual(t, shown.Ask == nil, true)
		page.calls()
		page.ConfirmHost(testGitPin)
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)

		page.answers(testGitRefused(SidecarGitRefusedOwnConnection))
		page.AddHost("git.example")
		page.settled()
		page.answers(testGitChecked(sidecarGitHostConfirmed))
		page.AllowOwnConnection("git.example")
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{
			"check git.example own false", "check git.example own true", "confirm git.example " + testGitPin + " own true",
		})
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeHostAdded)
	})
}

// The bytes of a key: the caller's are cleared at once, the ones sent once they
// were read, and a key that needs its passphrase is brought again while the
// repository waits for it.
func TestSidecarGitKeyIsBrought(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		page.answers(testGitRefused(SidecarGitRefusedNoKey))
		page.AddRepository(testGitAddress, "")
		page.settled()

		private, passphrase := []byte("private"), []byte("pass")
		page.answers(&sidecarGitEnd{refusalId: SidecarGitRefusedWrongPassphrase})
		page.BringKey("", "laptop", private, passphrase)
		connect.AssertEqual(t, bytes.Equal(private, make([]byte, 7)) && bytes.Equal(passphrase, make([]byte, 4)), true)
		shown := page.settled()
		connect.AssertEqual(t, shown.RefusalId, SidecarGitRefusedWrongPassphrase)
		connect.AssertEqual(t, shown.Ask.Id, SidecarGitAskNoKey)
		connect.AssertEqual(t, page.source.read, []string{"private", "pass"})

		page.answers(&sidecarGitEnd{key: "k1"})
		page.BringKey("", "laptop", []byte("private"), []byte("right"))
		shown = page.settled()
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeRepositoryAdded)
		connect.AssertEqual(t, page.calls(), []string{
			fmt.Sprintf("allow %s with \"\"", testGitAddress), `key "" "laptop" made false`, `key "" "laptop" made false`,
			fmt.Sprintf("allow %s with \"k1\"", testGitAddress),
		})
		for _, brought := range page.source.brought {
			connect.AssertEqual(t, bytes.Equal(brought, make([]byte, len(brought))), true)
		}

		// an empty passphrase is none, so that a key that has one is refused for the lack of it
		page.answers(&sidecarGitEnd{refusalId: SidecarGitRefusedKeyPassphrase})
		page.BringKey("", "laptop", []byte("private"), []byte{})
		connect.AssertEqual(t, page.settled().RefusalId, SidecarGitRefusedKeyPassphrase)
		connect.AssertEqual(t, page.source.brought[len(page.source.brought)-1] == nil, true)
		connect.AssertEqual(t, len(page.calls()), 1)

		// neither nothing nor a file that is no key becomes a new one
		page.BringKey("", "", nil, nil)
		connect.AssertEqual(t, page.settled().RefusalId, SidecarGitRefusedKeyNotPrivate)
		page.BringKey("", "", make([]byte, 1024*1024), nil)
		connect.AssertEqual(t, page.settled().RefusalId, SidecarGitRefusedKeyNotPrivate)
		connect.AssertEqual(t, len(page.calls()), 0)
	})
}

// A key takes another's place under its name, and can be removed unread.
func TestSidecarGitKeyIsReplacedAndRemoved(t *testing.T) {
	held := testGitReading(func(reading *sidecarGitReading) {
		reading.keys = []*SidecarGitKey{testGitKey("k1", nil), testGitKey("k2", func(key *SidecarGitKey) { key.Name, key.Unread = "", true })}
	})
	testGitPageShown(t, held, func(t *testing.T, page *testGitPage) {
		page.answers(&sidecarGitEnd{key: "k1", reading: held})
		page.MakeKey("k1", "")
		shown := page.settled()
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeKeyReplaced)
		connect.AssertEqual(t, shown.NewKey.Key, "k1")
		page.MakeKey("k2", "")
		page.MakeKey("k3", "")
		page.RemoveKey("k3")
		page.RemoveKey("k2")
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{`key "k1" "name of k1" made true`, "remove key k2"})
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeKeyRemoved)
	})
}

// What is on the list gets another key and is removed; a host that comes with
// the app is not.
func TestSidecarGitListIsChanged(t *testing.T) {
	held := testGitReading(func(reading *sidecarGitReading) {
		reading.keys = []*SidecarGitKey{testGitKey("k1", nil)}
		reading.hosts = append(reading.hosts, &SidecarGitHost{Name: "git.example"})
		reading.repositories = []*SidecarGitRepository{{Name: testGitName, Address: "ssh://" + testGitName}}
	})
	testGitPageShown(t, held, func(t *testing.T, page *testGitPage) {
		page.SetRepositoryKey(testGitName, "k1")
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().ActKey, testGitName)
		// one act at a time
		page.RemoveRepository(testGitName)
		connect.AssertEqual(t, page.settled().NoticeId, SidecarGitNoticeRepositoryKey)
		page.RemoveHost("known.example")
		// it isn't allowed there, so there is nothing to take back
		page.SetRepositoryCloudComputers(testGitName, false)
		page.SetRepositoryCloudComputers("git.example/ada/other", true)
		page.SetRepositoryCloudComputers(testGitName, true)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().ActId, SidecarGitActSetRepositoryCloud)
		connect.AssertEqual(t, page.settled().NoticeId, SidecarGitNoticeNone)
		page.RemoveRepository("git.example/ada/other")
		page.RemoveRepository(testGitName)
		connect.AssertEqual(t, page.settled().NoticeId, SidecarGitNoticeRepositoryRemoved)
		page.RemoveHost("git.example")
		connect.AssertEqual(t, page.settled().NoticeId, SidecarGitNoticeHostRemoved)
		connect.AssertEqual(t, page.calls(), []string{
			fmt.Sprintf("allow ssh://%s with \"k1\"", testGitName), "cloud ssh://" + testGitName + " true", "remove repository " + testGitName, "remove host git.example",
		})
	})
}

// An answer that was lost: nobody knows, so the page says to look, and is read
// again.
func TestSidecarGitAnswerIsLost(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		reads := page.source.reads
		page.source.set(func() { page.source.next = []testGitAnswer{{err: errors.New("no answer")}} })
		page.AddRepository(testGitAddress, "")
		shown := page.settled()
		connect.AssertEqual(t, shown.NoticeId, SidecarGitNoticeCheck)
		connect.AssertEqual(t, shown.NoticeName, testGitAddress)
		connect.AssertEqual(t, shown.ActId, SidecarGitActNone)
		connect.AssertEqual(t, page.source.reads, reads+1)
	})
}

// ur.io's page, and a device that only reads: everything shows and nothing is
// changed. One who left sees nothing and changes nothing, and a key that was on
// its way is cleared.
func TestSidecarGitChangesNothing(t *testing.T) {
	testGitPageShown(t, testGitReading(func(reading *sidecarGitReading) {
		reading.canChange, reading.suggested = false, nil
		reading.offId = SidecarGitRefusedOff
		reading.repositories = []*SidecarGitRepository{{Name: testGitName}}
	}), func(t *testing.T, page *testGitPage) {
		shown := page.settled()
		connect.AssertEqual(t, shown.CanChange || shown.AskPersonId != SidecarGitAskPersonNone, false)
		connect.AssertEqual(t, shown.OffId, SidecarGitRefusedOff)
		connect.AssertEqual(t, shown.Repositories.Len(), 1)
		page.SetPerson("ada", "ada@users.example", true)
		page.MakeKey("", "")
		page.BringKey("", "", []byte("private"), nil)
		page.AddHost("git.example")
		page.AddRepository(testGitAddress, "")
		page.RemoveRepository(testGitName)
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)

		page.source.set(func() { page.source.reading = testGitReading(nil) })
		page.Refresh()
		connect.AssertEqual(t, page.settled().CanChange, true)
		page.member.left.Store(true)
		page.BringKey("", "", []byte("private"), []byte("pass"))
		shown = page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)
		connect.AssertEqual(t, shown.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, shown.CanChange || 0 < shown.Hosts.Len(), false)
	})
}

// A read that fails keeps what is shown, and a refusal hides it with what was
// asked.
func TestSidecarGitReadFails(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		page.answers(testGitChecked(sidecarGitHostNew))
		page.AddHost("git.example")
		page.settled()
		page.source.set(func() { page.source.readErr = &sidecarReadError{offline: true, id: SidecarGitRefusedUnreachable} })
		page.Refresh()
		shown := page.settled()
		connect.AssertEqual(t, shown.Read.State, SidecarReadContent)
		connect.AssertEqual(t, shown.Read.Stale, SidecarStaleOffline)
		connect.AssertEqual(t, shown.Hosts.Len(), 1)
		connect.AssertEqual(t, shown.Ask.Id, SidecarGitAskHostKey)

		page.source.set(func() { page.source.readErr = &sidecarReadError{state: SidecarReadUnavailable} })
		page.Refresh()
		shown = page.settled()
		connect.AssertEqual(t, shown.Read.State, SidecarReadUnavailable)
		connect.AssertEqual(t, shown.Ask == nil && shown.Hosts.Len() == 0, true)
		page.calls()
		page.ConfirmHost(testGitPin)
		page.AddHost("git.example")
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)
	})
}

// A write outlives its page: one asked for before Close is still made, and its
// key cleared.
func TestSidecarGitKeyOutlivesThePage(t *testing.T) {
	testGitPageShown(t, testGitReading(nil), func(t *testing.T, page *testGitPage) {
		page.BringKey("", "laptop", []byte("private"), nil)
		page.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, page.source.changed == nil, true)
		connect.AssertEqual(t, page.calls(), []string{`key "" "laptop" made false`})
		connect.AssertEqual(t, slices.Contains(page.source.read, "private"), true)
		connect.AssertEqual(t, bytes.Equal(page.source.brought[0], make([]byte, 7)), true)

		late := []byte("private")
		page.BringKey("", "laptop", late, nil)
		sidecarViewSettle()
		connect.AssertEqual(t, len(page.calls()), 0)
		connect.AssertEqual(t, bytes.Equal(late, make([]byte, 7)), true)
	})
}
