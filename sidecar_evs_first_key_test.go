//go:build !ios_extension && !js

package sdk

// An app's file calls on a repo that this device was given a moment ago, whose first key another device is still to
// deliver (sidecar/evs_first_key.go): the call waits for the key and is made again, and past the bound says what it
// waited for. The key client is scripted and the time is a synctest bubble's, so nothing here depends on speed.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A key client that holds no key of any repo until take. Until then each ask for one is refused as a key on its way;
// after it, with errTestGkm, which no call waits for.
type testFirstKeyGkm struct {
	testRefusingGkm
	stateLock sync.Mutex
	taken     chan struct{}
	held      bool
	// how often a caller asked whether the key is held
	heldAskCount int
}

func newTestFirstKeyGkm() *testFirstKeyGkm {
	return &testFirstKeyGkm{taken: make(chan struct{})}
}

func (self *testFirstKeyGkm) take() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.held = true
	close(self.taken)
}

func (self *testFirstKeyGkm) RepoKeyHeld(repoId sidecar.Id) (bool, <-chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.heldAskCount += 1
	return self.held, self.taken
}

func (self *testFirstKeyGkm) heldAsks() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.heldAskCount
}

func (self *testFirstKeyGkm) key() (*sidecar.EvsRepoKey, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.held {
		return nil, sidecar.ErrGkmUnavailable
	}
	return nil, errTestGkm
}

func (self *testFirstKeyGkm) CurrentRepoKey(ctx context.Context, repoId sidecar.Id) (*sidecar.EvsRepoKey, error) {
	return self.key()
}

func (self *testFirstKeyGkm) EnsureWritable(ctx context.Context, repoId sidecar.Id) (*sidecar.EvsRepoKey, error) {
	return self.key()
}

// A verified state in which this device reads and writes one repo.
type testFirstKeyAuthView struct {
	sidecar.GkmAuthView
	sidecarId sidecar.Id
}

func (self *testFirstKeyAuthView) Pin() *bridge.AuthPin {
	return &bridge.AuthPin{}
}

func (self *testFirstKeyAuthView) Repo(repoId sidecar.Id) *protocol.AclRepo {
	return &protocol.AclRepo{RepoId: repoId.Bytes(), Kind: protocol.RepoKind_REPO_KIND_GENERAL}
}

func (self *testFirstKeyAuthView) RepoReadersAt(repoId sidecar.Id, at time.Time) []sidecar.Id {
	return []sidecar.Id{self.sidecarId}
}

// A core's file client over keys, whose requests reach nothing.
func newTestFirstKeyEvsClient(t *testing.T, keys sidecar.GkmClient, config sidecar.EvsConfigFunction) *sidecar.EvsClient {
	t.Helper()
	settings := sidecar.DefaultEvsSettings()
	settings.FirstKeyTimeout = time.Second
	client, err := sidecar.NewEvsClient(&sidecar.EvsClientArgs{
		NetworkId: sidecar.Id{0x71},
		EvsUrl:    "https://evs.sdktest.example",
		Transport: &testCountingTransport{},
		ServiceToken: func(ctx context.Context, resource string, scopes []string) (string, error) {
			return "", errors.New("a test's token refuses")
		},
		Sign: func(purpose string, signedType bridge.SignedType, body []byte, agentId *sidecar.Id) (*bridge.Signed, error) {
			return nil, errors.New("a test's signer refuses")
		},
		Identity: func() *sidecar.SidecarIdentity {
			return &sidecar.SidecarIdentity{NetworkId: sidecar.Id{0x71}, SidecarId: sidecar.Id{0x72}, ClientId: sidecar.Id{0x73}, Generation: 1}
		},
		Gkm: keys, Config: config, Store: testEmptySidecarStore{}, Settings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestSidecarEvsCallWaitsForTheFirstKey(t *testing.T) {
	view := &testFirstKeyAuthView{sidecarId: sidecar.Id{0x72}}
	for _, delivered := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			keys := newTestFirstKeyGkm()
			client := newTestFirstKeyEvsClient(t, keys, func() sidecar.GkmAuthView { return view })
			evs := newSidecarEvs(t.Context(), &sidecarEvsClientBackend{client: client}, defaultSidecarEvsSettings())
			defer evs.close()
			history := newTestEvsCallback[*SidecarHistory]()
			evs.History(testEvsRepoId(1), "notes/today.md", history)
			// the call stands still: it has answered, or it waits for the key
			synctest.Wait()
			if history.answerCount() != 0 {
				result, err := history.await(t)
				t.Fatalf("the call did not wait for the key: %+v, %v", result, err)
			}
			if delivered {
				keys.take()
				// made again with the key, it goes as far as this key client lets it
				if result, err := history.await(t); err != nil || result.Ok || result.Message != errTestGkm.Error() {
					t.Fatalf("the call made again: %+v, %v", result, err)
				}
				return
			}
			// the bubble's time goes on to the bound
			result, err := history.await(t)
			if err != nil || result.Ok || result.Code != sidecarEvsCodeUnavailable || !strings.HasPrefix(result.Message, "this device has no key of the repo yet") {
				t.Fatalf("the call no key came for: %+v, %v", result, err)
			}
			// the calls that answer a plain result say it in the same words
			if other := sidecarEvsResultOf("", sidecar.ErrEvsFirstKeyWaits); other.Code != result.Code || other.Message != result.Message {
				t.Errorf("a plain result says %+v", other)
			}
		})
	}
}

// Every call a person makes on one repo asks for the first key, a write from its content's first byte each time.
func TestSidecarEvsEveryRepoCallAsksForTheFirstKey(t *testing.T) {
	repoId := sidecar.Id(testEvsRepoId(1).id)
	reading := &sidecar.EvsReadArgs{Path: "notes/today.md", Version: 1}
	for _, call := range []struct {
		name string
		ask  func(ctx context.Context, backend *sidecarEvsClientBackend) error
	}{
		{"ReadHead", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.ReadHead(ctx, repoId, reading, io.Discard)
			return err
		}},
		{"ReadVersion", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.ReadVersion(ctx, repoId, reading, io.Discard)
			return err
		}},
		{"History", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.History(ctx, repoId, reading)
			return err
		}},
		{"Write", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.Write(ctx, repoId, &sidecar.EvsWriteArgs{Path: "notes/today.md", Content: strings.NewReader("today"), Size: 5})
			return err
		}},
		{"Erasures", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.Erasures(ctx, repoId)
			return err
		}},
		{"DropHistoryPreview", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.DropHistoryPreview(ctx, repoId, &sidecar.EvsDropPreviewArgs{Paths: []string{"notes/today.md"}})
			return err
		}},
		{"DropHistory", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.DropHistory(ctx, repoId, &sidecar.EvsDropHistoryArgs{})
			return err
		}},
		{"CancelDrop", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.CancelDrop(ctx, repoId, &sidecar.EvsCancelDropArgs{DropId: sidecar.Id{0x01}})
			return err
		}},
		{"Drops", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.Drops(ctx, repoId)
			return err
		}},
		{"PreviewFileErase", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.PreviewFileErase(ctx, repoId, &sidecar.EvsFileErasePreviewArgs{Path: "notes/today.md"})
			return err
		}},
		{"EraseFile", func(ctx context.Context, backend *sidecarEvsClientBackend) error {
			_, err := backend.EraseFile(ctx, repoId, &sidecar.EvsFileEraseArgs{})
			return err
		}},
	} {
		keys := newTestFirstKeyGkm()
		// no verified state yet, so nothing waits: each call ends at its first check
		client := newTestFirstKeyEvsClient(t, keys, func() sidecar.GkmAuthView { return nil })
		if err := call.ask(t.Context(), &sidecarEvsClientBackend{client: client}); err == nil {
			t.Errorf("%s went through with nothing behind it", call.name)
		}
		if keys.heldAsks() == 0 {
			t.Errorf("%s did not ask whether this device holds the repo's key", call.name)
		}
	}
}

// The write that waited for the first key starts over at its content's first byte.
func TestSidecarEvsWriteMadeAgainReadsItsContentFromTheStart(t *testing.T) {
	view := &testFirstKeyAuthView{sidecarId: sidecar.Id{0x72}}
	synctest.Test(t, func(t *testing.T) {
		keys := newTestFirstKeyGkm()
		client := newTestFirstKeyEvsClient(t, keys, func() sidecar.GkmAuthView { return view })
		backend := &sidecarEvsClientBackend{client: client}
		data := bytes.Repeat([]byte("today "), 64)
		content := &testSeekCountingReader{Reader: bytes.NewReader(data)}
		ended := make(chan error, 1)
		go func() {
			_, err := backend.Write(t.Context(), sidecar.Id(testEvsRepoId(1).id), &sidecar.EvsWriteArgs{
				Path: "notes/today.md", Content: content, Size: int64(len(data)),
			})
			ended <- err
		}()
		synctest.Wait()
		select {
		case err := <-ended:
			t.Fatalf("the write did not wait for the key: %v", err)
		default:
		}
		keys.take()
		if err := <-ended; !errors.Is(err, errTestGkm) {
			t.Fatalf("the write made again: %v", err)
		}
		if !slices.Equal(content.starts, []int64{0, 0}) {
			t.Errorf("the write read its content from %v", content.starts)
		}
	})
}

// A content that records the offset each read of the whole began at.
type testSeekCountingReader struct {
	*bytes.Reader
	starts []int64
}

func (self *testSeekCountingReader) Seek(offset int64, whence int) (int64, error) {
	at, err := self.Reader.Seek(offset, whence)
	self.starts = append(self.starts, at)
	return at, err
}
