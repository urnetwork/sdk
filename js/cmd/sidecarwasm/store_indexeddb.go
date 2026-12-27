//go:build js && wasm && (sidecar_http || sidecar_page)

// The page Worker's host (§18.10): its SidecarHost, whose Store is the core's sealed store over IndexedDB, whose
// KeyStore is the non-extractable WebCrypto root key (keystore_webcrypto.go), and whose TokenSource is nil, so §5.6's
// refresher runs. Sealing stays the core's: this file brings only the medium, so the core's sealed files, keychain.ur,
// keychain.wrap and unlock.wrap run here unchanged (§5.9, CORE-M1-02), and the medium only ever holds ciphertext,
// sidecar.json aside.
//
// One database for each person of a network, urnetwork-sidecar-v1-<instance>, whose instance is the core's own name for
// that person in that network (SidecarInstanceForMember): a team is one network of several people, and two of them may
// use one browser. Each database is its own sidecar instance with its own instance document, sidecar.json, and its own
// WebCrypto root key (§18.8's storage row, owner decision 217), so two people's Workers share nothing, and the person's
// Web Lock, which worker.js holds whenever the Worker has their sidecar open (§18.8's instance row), covers everything a
// Worker writes. The name is made from the ids the Worker parsed, never from the strings it was given.
//
// An earlier build named the database by the network alone, urnetwork-sidecar-v1-<network_id>. One that is there goes on
// being used by the person whose sidecar it holds, as its own sealed client token names them, and stays closed and as it
// is for anybody else (openMemberIndexedDb). Nothing shipped on the unsuffixed urnetwork-sidecar-v1, so nothing is
// migrated from it and nothing opens it.
//
// Each database holds three object stores: files, keyed by the instance's paths, keys, the key store's, and search,
// the index cache's files, which the backend routes there by path (store_search_indexeddb.go; D-SDK-24, SDK-M10-04).
// Each backend write is one readwrite transaction with durability strict, which commits whole or not at all, so a
// killed tab leaves the old record or the new one (§22.9's no torn writes), and commits only once the browser has the
// bytes on its disk.
//
// A browser clears an origin's storage bucket whole (§18.8's storage row), so an eviction takes every network's
// database at once, each one's files and key store together, and each reads as Absent with nothing recorded: the
// person's next Worker enrolls anew. A quota error, an abort or a database that will not open is Failed, never
// Absent.
//
// Every call here waits on the browser, so none may run inside a js.FuncOf callback (async_js.go). Safe for
// concurrent use from goroutines.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

// The databases and their object stores.
const (
	// a person's database is this and their instance's name
	indexedDbNamePrefix = "urnetwork-sidecar-v1-"
	// 2 adds the search store (SDK-M10-04); a version-1 database gains it at its next open
	indexedDbVersion     = 2
	indexedDbFilesStore  = "files"
	indexedDbKeysStore   = "keys"
	indexedDbKeyRangeEnd = "￿"
)

// The database of memberId in networkId, under prefix: indexedDbNamePrefix or a test's own.
func indexedDbMemberName(prefix string, networkId sidecar.Id, memberId sidecar.Id) string {
	return prefix + sidecar.SidecarInstanceForMember(networkId, memberId)
}

// The database an earlier build named by the network alone. None is made anew.
func indexedDbNetworkName(prefix string, networkId sidecar.Id) string {
	return prefix + networkId.String()
}

// Opens memberId's database of networkId, making it the first time: their own, or the one an earlier build named by the
// network alone where the sidecar it holds is theirs. That is asked of the database itself, reading only, so another
// person's is left closed and exactly as it was. A database that can't say now is an error and not a no: the person may
// find theirs at the next open, where a second one made meanwhile would hide it for good.
func openMemberIndexedDb(prefix string, networkId sidecar.Id, memberId sidecar.Id) (*indexedDb, error) {
	own, shared := indexedDbMemberName(prefix, networkId, memberId), indexedDbNetworkName(prefix, networkId)
	existing, err := openExistingIndexedDb(own)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		existing.close()
		return openIndexedDb(own)
	}
	if existing, err = openExistingIndexedDb(shared); err != nil {
		return nil, err
	}
	if existing == nil {
		return openIndexedDb(own)
	}
	holderId, err := sidecar.SidecarStateMember(pageInstanceArgs(existing, newWebCryptoKeyStore(existing)), networkId)
	existing.close()
	switch {
	case err == nil && holderId == memberId:
		return openIndexedDb(shared)
	case err == nil, errors.Is(err, sidecar.ErrSidecarStoreAbsent), errors.Is(err, sidecar.ErrSidecarKeystoreLost):
		// another person's, nobody's, or lost for good, when nobody can tell
		return openIndexedDb(own)
	}
	return nil, err
}

// An open IndexedDB database. Safe for concurrent use.
type indexedDb struct {
	name     string
	database js.Value
}

// Opens the database, making its object stores the first time.
func openIndexedDb(name string) (*indexedDb, error) {
	factory := js.Global().Get("indexedDB")
	if factory.IsUndefined() || factory.IsNull() {
		return nil, fmt.Errorf("%w: no IndexedDB", errBrowserCall)
	}
	request, err := requestIndexedDb(factory, name, indexedDbVersion)
	if err != nil {
		return nil, err
	}
	upgrade := js.FuncOf(func(this js.Value, args []js.Value) any {
		// a versionchange transaction is open only during this event, so the stores are made here, without waiting
		database := request.Get("result")
		names := database.Get("objectStoreNames")
		for _, store := range []string{indexedDbFilesStore, indexedDbKeysStore, indexedDbSearchStore} {
			if !names.Call("contains", store).Bool() {
				database.Call("createObjectStore", store)
			}
		}
		return nil
	})
	defer upgrade.Release()
	request.Set("onupgradeneeded", upgrade)
	database, err := awaitRequest(request)
	request.Set("onupgradeneeded", js.Null())
	if err != nil {
		return nil, err
	}
	return &indexedDb{name: name, database: database}, nil
}

// Opens the database at the version it has, nil where the browser has none by that name: asking makes none, for the
// upgrade that would is ended before it commits.
func openExistingIndexedDb(name string) (*indexedDb, error) {
	factory := js.Global().Get("indexedDB")
	if factory.IsUndefined() || factory.IsNull() {
		return nil, fmt.Errorf("%w: no IndexedDB", errBrowserCall)
	}
	request, err := requestIndexedDb(factory, name)
	if err != nil {
		return nil, err
	}
	absent := false
	upgrade := js.FuncOf(func(this js.Value, args []js.Value) any {
		// with no version asked for, only a database that isn't there is upgraded
		absent = true
		request.Get("transaction").Call("abort")
		return nil
	})
	defer upgrade.Release()
	request.Set("onupgradeneeded", upgrade)
	database, err := awaitRequest(request)
	request.Set("onupgradeneeded", js.Null())
	if absent {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &indexedDb{name: name, database: database}, nil
}

// Closes this connection to the database.
func (self *indexedDb) close() {
	self.database.Call("close")
}

// The request that opens name, at the version given or else the one it has. A browser that blocks the origin's storage
// throws instead of answering one, which syscall/js raises as a panic, so the Worker says it cannot open rather than end.
func requestIndexedDb(factory js.Value, name string, version ...any) (request js.Value, returnErr error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			returnErr = fmt.Errorf("%w: the browser blocks this origin's storage", errBrowserCall)
		}
	}()
	return factory.Call("open", append([]any{name}, version...)...), nil
}

// A transaction over one object store. readwrite ones ask for durability strict, so they commit once on the disk.
func (self *indexedDb) transaction(store string, readwrite bool) (js.Value, error) {
	mode := "readonly"
	options := js.Undefined()
	if readwrite {
		mode = "readwrite"
		options = js.ValueOf(map[string]any{"durability": "strict"})
	}
	var transaction js.Value
	var thrown error
	func() {
		defer func() {
			// a closed database or an unknown store throws, which syscall/js raises as a panic
			if recovered := recover(); recovered != nil {
				thrown = fmt.Errorf("%w: the transaction did not open", errBrowserCall)
			}
		}()
		transaction = self.database.Call("transaction", store, mode, options)
	}()
	return transaction, thrown
}

// The value under key, or undefined.
func (self *indexedDb) get(store string, key string) (js.Value, error) {
	transaction, err := self.transaction(store, false)
	if err != nil {
		return js.Undefined(), err
	}
	return awaitRequest(transaction.Call("objectStore", store).Call("get", key))
}

// Puts value under key in one transaction, returning once it committed.
func (self *indexedDb) put(store string, key string, value js.Value) error {
	transaction, err := self.transaction(store, true)
	if err != nil {
		return err
	}
	transaction.Call("objectStore", store).Call("put", value, key)
	return awaitTransaction(transaction)
}

// Adds value under key only if nothing is there, in one transaction: false when something was.
func (self *indexedDb) add(store string, key string, value js.Value) (bool, error) {
	transaction, err := self.transaction(store, true)
	if err != nil {
		return false, err
	}
	objectStore := transaction.Call("objectStore", store)
	request := objectStore.Call("count", key)
	answers := make(chan bool, 1)
	counted := js.FuncOf(func(this js.Value, args []js.Value) any {
		// still inside the transaction's event: add only where nothing is
		empty := request.Get("result").Int() == 0
		if empty {
			objectStore.Call("add", value, key)
		}
		select {
		case answers <- empty:
		default:
		}
		return nil
	})
	defer counted.Release()
	request.Set("onsuccess", counted)
	if err := awaitTransaction(transaction); err != nil {
		return false, err
	}
	select {
	case added := <-answers:
		return added, nil
	default:
		return false, fmt.Errorf("%w: the count never answered", errBrowserCall)
	}
}

// Deletes key in one transaction. Nothing there is not an error.
func (self *indexedDb) delete(store string, key string) error {
	transaction, err := self.transaction(store, true)
	if err != nil {
		return err
	}
	transaction.Call("objectStore", store).Call("delete", key)
	return awaitTransaction(transaction)
}

// One key a listing found, with its value's byte length.
type indexedDbListed struct {
	key       string
	byteCount int64
}

// Every key starting with prefix, in IndexedDB's key order, which for these ASCII paths is byte order.
func (self *indexedDb) list(store string, prefix string) ([]indexedDbListed, error) {
	listed := []indexedDbListed{}
	err := self.walk(store, prefix, func(item indexedDbListed) error {
		listed = append(listed, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return listed, nil
}

// Visits every key starting with prefix in list's order, one at a time in one transaction, until visit answers an
// error. visit must not wait on the browser.
func (self *indexedDb) walk(store string, prefix string, visit func(item indexedDbListed) error) error {
	transaction, err := self.transaction(store, false)
	if err != nil {
		return err
	}
	keyRange := js.Global().Get("IDBKeyRange").Call("bound", prefix, prefix+indexedDbKeyRangeEnd)
	request := transaction.Call("objectStore", store).Call("openCursor", keyRange)
	steps := make(chan browserAnswer, 1)
	stepped := js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case steps <- browserAnswer{value: request.Get("result")}:
		default:
		}
		return nil
	})
	failed := js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case steps <- browserAnswer{err: browserError(request.Get("error"))}:
		default:
		}
		return nil
	})
	defer stepped.Release()
	defer failed.Release()
	request.Set("onsuccess", stepped)
	request.Set("onerror", failed)
	for {
		// the goroutine this wakes runs before the event returns, so continue lands while the transaction is active
		step := <-steps
		if step.err != nil {
			return step.err
		}
		cursor := step.value
		if cursor.IsNull() || cursor.IsUndefined() {
			return nil
		}
		byteCount := int64(-1)
		if value := cursor.Get("value"); value.Type() == js.TypeObject {
			byteCount = int64(value.Get("byteLength").Int())
		}
		if err := visit(indexedDbListed{key: cursor.Get("key").String(), byteCount: byteCount}); err != nil {
			return err
		}
		cursor.Call("continue")
	}
}

// At most limit keys that start with prefix and come after `after`, in key order, and no value of theirs.
func (self *indexedDb) keysAfter(store string, prefix string, after string, limit int) ([]string, error) {
	transaction, err := self.transaction(store, false)
	if err != nil {
		return nil, err
	}
	keyRange := js.Global().Get("IDBKeyRange").Call("bound", after, prefix+indexedDbKeyRangeEnd, true, false)
	found, err := awaitRequest(transaction.Call("objectStore", store).Call("getAllKeys", keyRange, limit))
	if err != nil {
		return nil, err
	}
	keys := make([]string, found.Length())
	for i := range keys {
		keys[i] = found.Index(i).String()
	}
	return keys, nil
}

// The core's SidecarStoreBackend over the files object store, and the search store for the index cache's paths
// (indexedDbStoreOf). Temp files live in Go memory until their Rename, which is the one transaction that writes them,
// so nothing torn or temporary ever reaches IndexedDB.
type indexedDbStoreBackend struct {
	database *indexedDb
}

// A backend over database's files.
func newIndexedDbStoreBackend(database *indexedDb) *indexedDbStoreBackend {
	return &indexedDbStoreBackend{database: database}
}

// A browser failure as the core's Failed. Only the browser's error name survives, never a path (I-13).
func indexedDbFault(err error) error {
	return fmt.Errorf("%w: %v", sidecar.ErrSidecarStoreFailed, err)
}

// The bytes at path: Absent only when the database answers that nothing is there.
func (self *indexedDbStoreBackend) Open(path string) (io.ReadCloser, error) {
	value, err := self.database.get(indexedDbStoreOf(path), path)
	if err != nil {
		return nil, indexedDbFault(err)
	}
	if value.IsUndefined() {
		return nil, sidecar.ErrSidecarStoreAbsent
	}
	content, ok := bytesFromJs(value)
	if !ok {
		return nil, fmt.Errorf("%w: a record that is not bytes", sidecar.ErrSidecarStoreFailed)
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

// A buffer, which reaches IndexedDB at Rename.
func (self *indexedDbStoreBackend) CreateTemp() (sidecar.SidecarStoreBackendFile, error) {
	return &indexedDbStoreFile{backend: self}, nil
}

// A transaction is already whole and durable when it commits.
func (self *indexedDbStoreBackend) SyncDirectory(path string) error {
	return nil
}

// Deletes path.
func (self *indexedDbStoreBackend) Remove(path string) error {
	if err := self.database.delete(indexedDbStoreOf(path), path); err != nil {
		return indexedDbFault(err)
	}
	return nil
}

// Each path starting with prefix, sorted, with its byte count.
func (self *indexedDbStoreBackend) List(prefix string) ([]sidecar.SidecarStoreEntry, error) {
	listed, err := self.database.listRouted(prefix)
	if err != nil {
		return nil, indexedDbFault(err)
	}
	entries := []sidecar.SidecarStoreEntry{}
	for _, item := range listed {
		if !strings.HasPrefix(item.key, prefix) || item.byteCount < 0 {
			return nil, fmt.Errorf("%w: a record that is not bytes", sidecar.ErrSidecarStoreFailed)
		}
		entries = append(entries, sidecar.SidecarStoreEntry{Name: item.key, ByteCount: item.byteCount})
	}
	return entries, nil
}

// Counts the files of a directory that has only files, holding at most pageCount names: how the storage's mover knows
// that it accounted for each ref (the core's sidecarFlatFileCounter). A missing directory has none.
func (self *indexedDbStoreBackend) CountFlatFiles(ctx context.Context, directory string, pageCount int) (int, error) {
	if pageCount <= 0 {
		return 0, fmt.Errorf("%w: a count with no page", sidecar.ErrSidecarStoreFailed)
	}
	prefix, count := directory+"/", 0
	for _, store := range indexedDbStoresListing(prefix) {
		for after := prefix; ; {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			keys, err := self.database.keysAfter(store, prefix, after, pageCount)
			if err != nil {
				return 0, indexedDbFault(err)
			}
			for _, key := range keys {
				if name, ok := strings.CutPrefix(key, prefix); !ok || strings.Contains(name, "/") {
					return 0, fmt.Errorf("%w: a directory that has more than files", sidecar.ErrSidecarStoreFailed)
				}
			}
			count += len(keys)
			if len(keys) < pageCount {
				break
			}
			after = keys[len(keys)-1]
		}
	}
	return count, nil
}

// Temp files never reach IndexedDB, so a kill leaves none.
func (self *indexedDbStoreBackend) RemoveTemp() error {
	return nil
}

// An appender over path's record: each Sync writes the whole record in one transaction, so a kill leaves the record as
// of the last Sync, which state_log.go reads as a log with no torn tail.
func (self *indexedDbStoreBackend) OpenAppend(path string) (sidecar.SidecarStoreBackendAppendFile, bool, error) {
	value, err := self.database.get(indexedDbStoreOf(path), path)
	if err != nil {
		return nil, false, indexedDbFault(err)
	}
	made := value.IsUndefined()
	content := []byte{}
	if !made {
		var ok bool
		content, ok = bytesFromJs(value)
		if !ok {
			return nil, false, fmt.Errorf("%w: a record that is not bytes", sidecar.ErrSidecarStoreFailed)
		}
	} else if err := self.database.put(indexedDbStoreOf(path), path, bytesToJs(content)); err != nil {
		return nil, false, indexedDbFault(err)
	}
	return &indexedDbAppendFile{backend: self, path: path, content: content}, made, nil
}

// A file not yet renamed in: what was written, in the pieces it came in, a sealed file's chunks. One buffer would take
// two to four times the file as it doubles, in linear memory, which never shrinks.
type indexedDbStoreFile struct {
	backend   *indexedDbStoreBackend
	pieces    [][]byte
	byteCount int
	done      bool
}

// Keeps a copy of p.
func (self *indexedDbStoreFile) Write(p []byte) (int, error) {
	if self.done {
		return 0, sidecar.ErrSidecarStoreFailed
	}
	if 0 < len(p) {
		self.pieces = append(self.pieces, bytes.Clone(p))
		self.byteCount += len(p)
	}
	return len(p), nil
}

// The bytes become durable with the transaction at Rename.
func (self *indexedDbStoreFile) Sync() error {
	return nil
}

// Writes the whole file at path in one transaction.
func (self *indexedDbStoreFile) Rename(path string) error {
	if self.done {
		return sidecar.ErrSidecarStoreFailed
	}
	self.done = true
	content := js.Global().Get("Uint8Array").New(self.byteCount)
	at := 0
	for _, piece := range self.pieces {
		js.CopyBytesToJS(content.Call("subarray", at), piece)
		at += len(piece)
	}
	// the browser has them now, and the transaction waits
	self.pieces = nil
	if err := self.backend.database.put(indexedDbStoreOf(path), path, content); err != nil {
		return indexedDbFault(err)
	}
	return nil
}

// Drops what was written.
func (self *indexedDbStoreFile) Discard() error {
	self.done = true
	self.pieces = nil
	return nil
}

// An appender holding the record as last read or synced, plus what was written since.
type indexedDbAppendFile struct {
	backend *indexedDbStoreBackend
	path    string
	content []byte
	closed  bool
}

// Appends p in memory, durable at the next Sync.
func (self *indexedDbAppendFile) Write(p []byte) (int, error) {
	if self.closed {
		return 0, sidecar.ErrSidecarStoreFailed
	}
	self.content = append(self.content, p...)
	return len(p), nil
}

// The record's length with what was written since.
func (self *indexedDbAppendFile) Size() (int64, error) {
	return int64(len(self.content)), nil
}

// Cuts to byteCount, durable at the next Sync.
func (self *indexedDbAppendFile) Truncate(byteCount int64) error {
	if self.closed || byteCount < 0 || int64(len(self.content)) < byteCount {
		return sidecar.ErrSidecarStoreFailed
	}
	self.content = self.content[:byteCount]
	return nil
}

// Writes the whole record in one transaction.
func (self *indexedDbAppendFile) Sync() error {
	if self.closed {
		return sidecar.ErrSidecarStoreFailed
	}
	if err := self.backend.database.put(indexedDbStoreOf(self.path), self.path, bytesToJs(self.content)); err != nil {
		return indexedDbFault(err)
	}
	return nil
}

// Ends the appender.
func (self *indexedDbAppendFile) Close() error {
	self.closed = true
	return nil
}

// The page Worker's SidecarHost for one person in one network: their instance's sealed store, the WebCrypto key store and no
// TokenSource, so §5.6's sidecarTokenManager refreshes.
type pageHost struct {
	instance  *sidecar.SidecarInstance
	networkId *sidecar.Id
	keyStore  sidecar.SidecarKeyStore
	pageHostInputs
}

// The instance's store for this network, sealed by the core over IndexedDB.
func (self *pageHost) Store() sidecar.SidecarStore {
	return self.instance.Store(self.networkId)
}

// The WebCrypto key store, or the quick burner's memory one.
func (self *pageHost) KeyStore() sidecar.SidecarKeyStore {
	return self.keyStore
}

// None: the core's refresher runs (§18.10).
func (self *pageHost) TokenSource() sidecar.SidecarTokenSource {
	return nil
}

// An instance on database, one person's, and keyStore, over the same database, with this leg's settings
// (newPageSettings), whose pass carries §5.9's wasm cost for Argon2id, 19 MiB, t=2, p=1, since js/wasm runs one thread
// and a Worker has a phone's memory, not a desktop's (the root's settings_pass_wasm.go, its one source). The caller opens database once, with
// openIndexedDb, and shares it with the key store; a database that will not open is an error there, never an empty
// instance, so a Worker never enrolls anew over a store it merely failed to read.
func newPageInstance(ctx context.Context, database *indexedDb, keyStore sidecar.SidecarKeyStore) (*sidecar.SidecarInstance, error) {
	return sidecar.NewSidecarInstance(ctx, pageInstanceArgs(database, keyStore))
}

// What an instance on database is made of.
func pageInstanceArgs(database *indexedDb, keyStore sidecar.SidecarKeyStore) *sidecar.SidecarInstanceArgs {
	return &sidecar.SidecarInstanceArgs{
		Backend:  newIndexedDbStoreBackend(database),
		KeyStore: keyStore,
		Settings: newPageSettings(),
	}
}
