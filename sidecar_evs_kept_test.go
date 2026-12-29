//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A person's read of a repo that the network's log doesn't name is made where this device still keeps it, and ends as the
// read there does. A repo kept nowhere here is answered as before, and one that the log names is read as ever.
func TestSidecarEvsReadsWhatThisDeviceKeptWhereItIs(t *testing.T) {
	repoId := sidecar.Id(testEvsRepoId(1).id)
	view := &testFirstKeyAuthView{sidecarId: sidecar.Id{0x72}}
	client := func(config sidecar.EvsConfigFunction) *sidecar.EvsClient {
		keys := newTestFirstKeyGkm()
		keys.take()
		return newTestFirstKeyEvsClient(t, keys, config)
	}
	inUse := client(func() sidecar.GkmAuthView { return nil })
	named := client(func() sidecar.GkmAuthView { return view })
	reading := &sidecar.EvsReadArgs{Path: "notes/today.md", Version: 1}
	for _, call := range []struct {
		name string
		ask  func(backend *sidecarEvsClientBackend) error
	}{
		{"ReadHead", func(backend *sidecarEvsClientBackend) error {
			_, err := backend.ReadHead(t.Context(), repoId, reading, io.Discard)
			return err
		}},
		{"ReadVersion", func(backend *sidecarEvsClientBackend) error {
			_, err := backend.ReadVersion(t.Context(), repoId, reading, io.Discard)
			return err
		}},
		{"History", func(backend *sidecarEvsClientBackend) error {
			_, err := backend.History(t.Context(), repoId, reading)
			return err
		}},
	} {
		// the store in use names no such repo, and the read where it is kept ends as that store's client says
		askCount, keptErr := 0, error(nil)
		kept := func(ctx context.Context, askedId sidecar.Id, read func(repo *sidecar.EvsRepo) error) error {
			askCount += 1
			if askedId != repoId {
				t.Errorf("%s asks for another repo", call.name)
			}
			keptErr = read(named.Repo(askedId))
			return keptErr
		}
		if err := call.ask(&sidecarEvsClientBackend{client: inUse, kept: kept}); askCount != 1 || keptErr == nil ||
			!errors.Is(err, keptErr) || errors.Is(err, sidecar.ErrEvsNoConfig) {
			t.Errorf("%s of a kept repo asked where it is %d times and answers %v, where the read there ends with %v", call.name, askCount, err, keptErr)
		}
		if err := call.ask(&sidecarEvsClientBackend{client: named, kept: kept}); askCount != 1 || err == nil {
			t.Errorf("%s of a repo that the log names asked where it is kept, %d times: %v", call.name, askCount, err)
		}
		nowhere := func(context.Context, sidecar.Id, func(repo *sidecar.EvsRepo) error) error {
			return sidecar.ErrStorageRepoNotKept
		}
		if err := call.ask(&sidecarEvsClientBackend{client: inUse, kept: nowhere}); !errors.Is(err, sidecar.ErrEvsNoConfig) || errors.Is(err, sidecar.ErrStorageRepoNotKept) {
			t.Errorf("%s of a repo kept nowhere here answers %v", call.name, err)
		}
	}
}
