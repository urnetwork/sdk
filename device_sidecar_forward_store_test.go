//go:build !js

package sdk

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// A role's store over a test's key store and directory, open.
func testingForwardRole(t *testing.T, store *testingForwardKeyStore, directory string, networkId connect.Id) *deviceLocalForwarding {
	t.Helper()
	files, err := newSdkForwardFileStore(filepath.Join(directory, "network"))
	if err != nil {
		t.Fatal(err)
	}
	role := &deviceLocalForwarding{
		networkId: networkId,
		keys:      newDeviceForwardKeys(&deviceForwardSecrets{store: store}, networkId),
		files:     files,
		settings:  defaultDeviceForwardingSettings(),
	}
	if err := role.openStore(true); err != nil {
		t.Fatal(err)
	}
	return role
}

// Every record goes to disk sealed: a file opens with UFS1 and holds no byte of its plaintext, reads back whole, and a
// flipped byte fails the read, never as absent; the Forwarder's absent is the root's, and its listing leaves the
// posture's records out.
func TestForwardStoreSealsEveryRecord(t *testing.T) {
	store := newTestingForwardKeyStore()
	directory := t.TempDir()
	role := testingForwardRole(t, store, directory, connect.NewId())
	plaintext := bytes.Repeat([]byte("synthetic-forward-record "), 4096)
	posture := &deviceForwardPrefixStore{store: role.sealed, prefix: deviceForwardPosturePrefix}
	if err := posture.Write("manifest", func(writer io.Writer) error {
		_, err := writer.Write(plaintext)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	writer, err := role.forwarderStore.Create("log/00000000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	writer.Write(plaintext[:100])
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"posture/manifest", "log/00000000000000000001"} {
		onDisk, err := os.ReadFile(filepath.Join(directory, "network", filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(onDisk, []byte("UFS1")) || bytes.Contains(onDisk, []byte("synthetic-forward-record")) {
			t.Errorf("%s is not sealed on disk", path)
		}
	}
	reader, err := posture.Open("manifest")
	if err != nil {
		t.Fatal(err)
	}
	read, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || !bytes.Equal(read, plaintext) {
		t.Fatalf("the record read back %d bytes, %v", len(read), err)
	}
	if names, err := posture.List(); err != nil || !slices.Equal(names, []string{"manifest"}) {
		t.Errorf("the posture's view lists %v, %v", names, err)
	}
	entries, err := role.forwarderStore.List("")
	if err != nil || len(entries) != 1 || entries[0].Name != "log/00000000000000000001" || entries[0].ByteCount <= 100 {
		t.Errorf("the Forwarder's listing %+v, %v", entries, err)
	}
	if _, err := role.forwarderStore.Open("compiled"); !errors.Is(err, sidecar.ErrSidecarStoreAbsent) {
		t.Errorf("a record never written opened as %v", err)
	}

	path := filepath.Join(directory, "network", "posture", "manifest")
	onDisk, _ := os.ReadFile(path)
	onDisk[len(onDisk)/2] ^= 1
	if err := os.WriteFile(path, onDisk, 0600); err != nil {
		t.Fatal(err)
	}
	reader, err = posture.Open("manifest")
	if err == nil {
		_, err = io.ReadAll(reader)
		reader.Close()
	}
	if !errors.Is(err, sidecardevice.ErrPostureStoreFailed) || errors.Is(err, sidecardevice.ErrPostureStoreAbsent) {
		t.Errorf("a flipped byte read as %v", err)
	}

	// the same files under another root key open to nothing
	other := newTestingForwardKeyStore()
	reopened := testingForwardRole(t, other, directory, connect.NewId())
	if _, err := reopened.forwarderStore.Open("log/00000000000000000001"); err == nil {
		readerOther, _ := reopened.forwarderStore.Open("log/00000000000000000001")
		if readerOther != nil {
			if _, err := io.ReadAll(readerOther); err == nil {
				t.Error("another root key opened the record")
			}
		}
	}
}

// A name outside the store, a third segment or a dot, is refused before anything is written.
func TestForwardStoreRefusesNamesOutsideIt(t *testing.T) {
	files, err := newSdkForwardFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../escape", "a/b/c", ".hidden", "Upper", "log/../x", ""} {
		if err := files.Write(name, func(writer io.Writer) error { return nil }); !errors.Is(err, sidecardevice.ErrPostureStoreFailed) {
			t.Errorf("%q was written: %v", name, err)
		}
	}
	if _, err := newSdkForwardFileStore("relative"); err == nil {
		t.Error("a relative directory made a store")
	}
}

// The networks file keeps the order the networks joined, each once, and a removal drops one.
func TestForwardNetworksKeepJoinOrder(t *testing.T) {
	networks := &deviceForwardNetworks{directoryPath: t.TempDir()}
	first, second := connect.NewId(), connect.NewId()
	if listed, err := networks.list(); err != nil || len(listed) != 0 {
		t.Fatalf("no file listed %v, %v", listed, err)
	}
	for _, networkId := range []connect.Id{second, first, second} {
		if err := networks.add(networkId); err != nil {
			t.Fatal(err)
		}
	}
	if listed, _ := networks.list(); !slices.Equal(listed, []connect.Id{second, first}) {
		t.Errorf("listed %v", listed)
	}
	if err := networks.remove(second); err != nil {
		t.Fatal(err)
	}
	if listed, _ := networks.list(); !slices.Equal(listed, []connect.Id{first}) {
		t.Errorf("after the removal listed %v", listed)
	}
	os.WriteFile(filepath.Join(networks.directoryPath, deviceForwardNetworksFileName), []byte("not an id\n"), 0600)
	if _, err := networks.list(); err == nil {
		t.Error("a networks file that does not read listed")
	}
}

// A batched record (CreateBatched, QD-1837) is sealed and renamed in as any other, and reads back at once, but only its
// data is handed to the drive, with neither the file nor its directory flushed, until SyncBatch syncs the network's
// directory once; a record written durably still flushes its file and its directory; a sync that fails names no path.
func TestForwardStoreFlushesABatchAtItsSync(t *testing.T) {
	directory := t.TempDir()
	role := testingForwardRole(t, newTestingForwardKeyStore(), directory, connect.NewId())
	counts := map[string]int{}
	var syncFailure error
	counted := *role.files.ops
	counted.syncFile = func(file *os.File) error {
		counts["file"] += 1
		return deviceForwardPathOps.syncFile(file)
	}
	counted.syncDir = func(path string) error {
		counts["directory"] += 1
		return deviceForwardPathOps.syncDir(path)
	}
	counted.syncBatchedFile = func(file *os.File) error {
		counts["batched file"] += 1
		return deviceForwardPathOps.syncBatchedFile(file)
	}
	counted.syncBatch = func(path string) error {
		counts["batch"] += 1
		if syncFailure != nil {
			return syncFailure
		}
		return deviceForwardPathOps.syncBatch(path)
	}
	role.files.ops = &counted
	forwarderStore := role.forwarderStore
	commit := func(create func(name string) (sidecar.SidecarStoreWriter, error), name string, data []byte) {
		t.Helper()
		writer, err := create(name)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		if _, err := writer.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := writer.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	if err := forwarderStore.SyncBatch(); err != nil || counts["batch"] != 0 {
		t.Fatalf("a store with nothing written synced %d times: %v", counts["batch"], err)
	}
	// the network's directory and keys/ made by a durable record first
	commit(forwarderStore.Create, "keys/00", []byte("a durable key record"))
	if counts["file"] != 1 || counts["batched file"] != 0 || counts["directory"] < 1 {
		t.Fatalf("a durable record's flushes: %v", counts)
	}
	clear(counts)

	names := []string{"keys/01", "keys/02", "keys/03"}
	for _, name := range names {
		commit(forwarderStore.CreateBatched, name, []byte("a batched key record "+name))
	}
	if counts["batched file"] != len(names) || counts["file"] != 0 || counts["directory"] != 0 || counts["batch"] != 0 {
		t.Fatalf("a batch's flushes before its sync: %v", counts)
	}
	for _, name := range names {
		onDisk, err := os.ReadFile(filepath.Join(directory, "network", filepath.FromSlash(name)))
		if err != nil || !bytes.HasPrefix(onDisk, []byte("UFS1")) || bytes.Contains(onDisk, []byte("a batched key record")) {
			t.Fatalf("%s is not sealed on disk: %v", name, err)
		}
		reader, err := forwarderStore.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		read, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || string(read) != "a batched key record "+name {
			t.Fatalf("%s reads back %q: %v", name, read, err)
		}
	}
	if entries, err := forwarderStore.List("keys/"); err != nil || len(entries) != len(names)+1 {
		t.Fatalf("the store lists %+v: %v", entries, err)
	}
	if err := forwarderStore.SyncBatch(); err != nil || counts["batch"] != 1 {
		t.Fatalf("the batch's sync ran %d times: %v", counts["batch"], err)
	}
	clear(counts)

	commit(forwarderStore.Create, "compiled", []byte("a durable record"))
	if counts["file"] != 1 || counts["directory"] != 1 || counts["batched file"] != 0 || counts["batch"] != 0 {
		t.Fatalf("a durable record's flushes after a batch: %v", counts)
	}

	syncFailure = &os.PathError{Op: "syncfs", Path: directory, Err: errors.New("the test's drive refused a flush")}
	err := forwarderStore.SyncBatch()
	if !errors.Is(err, sidecardevice.ErrPostureStoreFailed) || strings.Contains(err.Error(), directory) {
		t.Fatalf("a failed sync answered %v", err)
	}
}

// A role's live store resolves its records under its leased directory handle (os.Root), and the batch's sync opens
// the network's directory and those under it through the same handle.
func TestForwardStoreSyncsABatchThroughItsRoot(t *testing.T) {
	parent := t.TempDir()
	root, err := os.OpenRoot(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := newRootedSdkForwardFileStore(root, newDeviceForwardRootOps(root), "network")
	if err := files.syncBatch(); err != nil {
		t.Fatalf("a store with nothing written: %v", err)
	}
	batch := &sdkForwardBatchFiles{files: files}
	for _, name := range []string{"keys/01", "head/01", "compiled"} {
		if err := batch.Write(name, func(writer io.Writer) error {
			_, err := io.WriteString(writer, "a batched record")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.syncBatch(); err != nil {
		t.Fatalf("the batch's sync through the root: %v", err)
	}
	if names, err := files.List(); err != nil || !slices.Equal(names, []string{"compiled", "head/01", "keys/01"}) {
		t.Fatalf("the store lists %v: %v", names, err)
	}
	if data, err := os.ReadFile(filepath.Join(parent, "network", "keys", "01")); err != nil || string(data) != "a batched record" {
		t.Fatalf("the record on disk: %q, %v", data, err)
	}
}
