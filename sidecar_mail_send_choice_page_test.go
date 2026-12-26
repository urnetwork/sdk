//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/urnetwork/sidecar"
)

// One directory of a store, in memory.
type testMemorySidecarStore struct {
	files  map[string][]byte
	failed error
}

type testMemorySidecarStoreWriter struct {
	bytes.Buffer
	commit func(data []byte)
}

func (self *testMemorySidecarStoreWriter) Commit() error {
	self.commit(self.Bytes())
	return nil
}

func (self *testMemorySidecarStoreWriter) Close() error {
	return nil
}

func (self *testMemorySidecarStore) Open(name string) (io.ReadCloser, error) {
	if self.failed != nil {
		return nil, self.failed
	}
	data, ok := self.files[name]
	if !ok {
		return nil, sidecar.ErrSidecarStoreAbsent
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (self *testMemorySidecarStore) Create(name string) (sidecar.SidecarStoreWriter, error) {
	return &testMemorySidecarStoreWriter{commit: func(data []byte) { self.files[name] = bytes.Clone(data) }}, nil
}

func (self *testMemorySidecarStore) Remove(name string) error {
	delete(self.files, name)
	return nil
}

func (self *testMemorySidecarStore) List(prefix string) ([]sidecar.SidecarStoreEntry, error) {
	return nil, nil
}

func (self *testMemorySidecarStore) Directory(name string, class string) (sidecar.SidecarStore, error) {
	return self, nil
}

// "Send when approved" in ur.io is off until this browser's person chose it, and holds
// for this device in this network alone.
func TestSidecarPageSendWhenApprovedIsThisDevicesChoice(t *testing.T) {
	store := &testMemorySidecarStore{files: map[string][]byte{}}
	own := &sidecarPageSendWhenApproved{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId()}
	is := func(choice *sidecarPageSendWhenApproved, want bool, when string) {
		t.Helper()
		if on, err := choice.isKept(store); err != nil || on != want {
			t.Errorf("%s it is %v, %v", when, on, err)
		}
	}
	is(own, false, "before anybody chose")
	if err := own.keep(store, true); err != nil {
		t.Fatal(err)
	}
	is(own, true, "once chosen")
	is(&sidecarPageSendWhenApproved{NetworkId: own.NetworkId, SidecarId: sidecar.NewId()}, false, "for a device that was set up again")
	is(&sidecarPageSendWhenApproved{NetworkId: sidecar.NewId(), SidecarId: own.SidecarId}, false, "for another network")
	if err := own.keep(store, false); err != nil {
		t.Fatal(err)
	}
	is(own, false, "once taken back")

	for _, data := range []string{"", "{}", "null", "true", string(bytes.Repeat([]byte(" "), 2*sidecarPageSendWhenApprovedMaxByteCount)) + "{}"} {
		store.files[sidecarPageSendWhenApprovedFile] = []byte(data)
		is(own, false, "with a record that can't be read")
	}
	store.failed = errors.New("made up")
	if on, err := own.isKept(store); err == nil || on {
		t.Errorf("with a store that fails it is %v, %v", on, err)
	}
}
