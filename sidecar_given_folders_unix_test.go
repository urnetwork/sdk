//go:build !ios_extension && !sidecar_http && !js && !windows

package sdk

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The app's answers are the core's errors, a descriptor is closed by the sdk, and an app that fails or doesn't answer is an
// answer too.
func TestSidecarGivenFolderHostAnswersTheCore(t *testing.T) {
	app := &testGivenFolderApp{root: t.TempDir(), dup: func(file *os.File) (int, error) { return syscall.Dup(int(file.Fd())) }}
	access := &sidecarGivenFolderAccess{host: app}
	connect.AssertEqual(t, access.Write(t.Context(), nil, "a.txt", []byte("one"), false), nil)
	if err := access.Write(t.Context(), nil, "a.txt", []byte("two"), false); !errors.Is(err, sidecar.ErrGivenFolderFileExists) {
		t.Errorf("a file that is there: %v", err)
	}
	file, err := access.Open(t.Context(), nil, "a.txt")
	connect.AssertEqual(t, err, nil)
	data, err := io.ReadAll(file)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, string(data), "one")
	connect.AssertEqual(t, file.Close(), nil)
	if _, err := access.Open(t.Context(), nil, "b.txt"); !errors.Is(err, sidecar.ErrGivenFolderFileNone) {
		t.Errorf("no file: %v", err)
	}
	entries, err := access.List(t.Context(), nil, "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []any{len(entries), entries[0].Directory, entries[1].ByteCount}, []any{2, true, int64(3)})
	if err := access.Remove(t.Context(), nil, "a.txt"); !errors.Is(err, sidecar.ErrGivenFolderFailed) {
		t.Errorf("an app that fails: %v", err)
	}
	app.hold = make(chan struct{})
	defer close(app.hold)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := access.Open(ctx, nil, "a.txt"); !errors.Is(err, sidecar.ErrGivenFolderAway) {
		t.Errorf("an app that doesn't answer: %v", err)
	}
}
