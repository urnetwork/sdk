//go:build !sidecar_page

package sdk

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"

	"github.com/urnetwork/connect"
)

const (
	// what an open store keeps, whatever its peer count: its 256 entries, 28
	// KiB in a 32-KiB size class, and 4 KiB for the store itself and its path
	peerPinStoreMemoryByteCount  = 36 * 1024
	peerPinStoreMaxPeerCount     = 256
	peerPinStoreMaxFileByteCount = 128 * 1024
)

// What a load of a file of fileByteCount allocates at most beside what the
// store keeps: the input buffer, and the JSON decoder's window, tokens and
// strings, which for a file that is one long name each take its size.
func peerPinStoreLoadByteCount(fileByteCount int64) connect.ByteCount {
	return 4*connect.ByteCount(max(0, fileByteCount)) + 16*1024
}

// What a commit of entryCount entries allocates: its output buffer of
// bufferByteCount, a peer's name for each entry, the staged file, and the
// allocator's rounding of the buffer.
func peerPinStoreCommitByteCount(bufferByteCount int, entryCount int) connect.ByteCount {
	return connect.ByteCount(bufferByteCount) + 64*connect.ByteCount(entryCount) + 12*1024
}

var (
	errPeerPinStoreBudget     = errors.New("peer identity pin store memory budget is full")
	errPeerPinStoreCapacity   = errors.New("peer identity pin store capacity is full")
	errPeerPinStoreOversize   = errors.New("peer identity pin store exceeds 128 KiB")
	errPeerPinStoreCorrupt    = errors.New("peer identity pin store is invalid")
	errPeerPinStoreIO         = errors.New("peer identity pin store persistence failed")
	errPeerPinStoreClosed     = errors.New("peer identity pin store is closed")
	errPeerPinStoreSuperseded = errors.New("peer identity pin store owner is superseded")
	errPeerPinStoreRollback   = errors.New("peer identity pin store refused a generation rollback or conflict")
)

type boundedPeerPinEntry struct {
	peer connect.Id
	pin  connect.ClientKeyPin
}

// One fixed owner, not a growing map or a global serialization pool. The store
// reserves what it keeps, peerPinStoreMemoryByteCount, once when it opens. The
// input and output of a load or a commit (at most 129 KiB, sized to the file or
// to the entries written) with their bounded JSON decoder/token/scanner scratch
// are dropped when it returns, and are counted beside the reservation while it
// runs (connect TransferMemoryBudget.Count): never refused and never waited
// for, so no key is lost to a full root, and the locks a commit holds wait on
// nothing. Until 2026-12-24 the store reserved 1 MiB for its life, room for the
// largest load: with the root cut to half, 3.6 MiB of 7.2 at 32/32, that was
// more than a quarter of what the received data could have.
//
// Entries are ordered least recently committed or admitted first, in memory
// and in the file. A new peer in a full store takes the place of the first
// entry (owner decision, 2026-11-16: refusing it ended every new post-quantum
// session once a phone had pinned 256 providers, since a required session
// treats a refused pin as terminal). The evicted peer is unpinned, a first
// contact again; the store-wide signed-history latch stays set, so its next
// session still needs signed evidence and can never fall back to unsigned.
type boundedPeerPinData struct {
	entries    [peerPinStoreMaxPeerCount]boundedPeerPinEntry
	count      int
	signedSeen bool
}

type boundedPeerPinStats struct {
	PeerCount int
	// stays 0 since a commit to a full store evicts (Evictions); kept for the
	// transfer diagnostics' peer_pin_capacity_refusals field
	CapacityRefusals    uint64
	Evictions           uint64
	PersistenceFailures uint64
	RollbackRefusals    uint64
	StateFailures       uint64
}

type boundedPeerClientKeyPinStore struct {
	stateLock     sync.Mutex
	localState    *LocalState
	owner         *deviceAuthPublicationGate
	generation    uint64
	budget        *connect.TransferMemoryBudget
	path          string
	durableRename peerPinDurableRename
	data          *boundedPeerPinData
	failure       error
	stats         boundedPeerPinStats
	// Installed only by tests before concurrent operations begin.
	testingCommitStep func(string) error
}

var _ connect.AtomicPeerClientKeyPinStore = (*boundedPeerClientKeyPinStore)(nil)

func newBoundedPeerClientKeyPinStore(state *LocalState, owner *deviceAuthPublicationGate, budget *connect.TransferMemoryBudget) (*boundedPeerClientKeyPinStore, error) {
	store, err := prepareBoundedPeerClientKeyPinStore(state, owner, budget)
	if err != nil {
		return nil, err
	}
	if err := store.activate(); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// Device construction prepares before provider allocation, but publishes only
// after auth succeeds. Failed preparation must not supersede a serving store.
func prepareBoundedPeerClientKeyPinStore(state *LocalState, owner *deviceAuthPublicationGate, budget *connect.TransferMemoryBudget) (*boundedPeerClientKeyPinStore, error) {
	if budget == nil || !budget.TryReserve(peerPinStoreMemoryByteCount) {
		return nil, errPeerPinStoreBudget
	}
	if state == nil || state.localStorageDir == "" || len(state.localStorageDir) > 4096 {
		budget.Release(peerPinStoreMemoryByteCount)
		return nil, errPeerPinStoreIO
	}
	store := &boundedPeerClientKeyPinStore{
		localState: state, owner: owner, budget: budget,
		path:          filepath.Join(state.localStorageDir, peerClientKeyPinsFileName),
		durableRename: peerPinDurableRenameFor(runtime.GOOS),
		data:          new(boundedPeerPinData),
	}
	state.authStateLock.Lock()
	err := store.loadWithLock()
	if err == nil {
		state.peerPinStoreGeneration++
		store.generation = state.peerPinStoreGeneration
	}
	state.authStateLock.Unlock()
	if err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// Standalone stores reread and publish under the same local-state lock.
// Device construction includes these steps in its auth publication transaction.
func (self *boundedPeerClientKeyPinStore) activate() error {
	self.localState.authStateLock.Lock()
	defer self.localState.authStateLock.Unlock()
	if err := self.prepareActivationWithLock(self.localState.deviceAuthOwner); err != nil {
		return err
	}
	self.publishWithLock()
	return nil
}

// Caller holds localState.authStateLock through publication. Rereading must
// precede durable auth changes; a retiring generation may have added pins.
func (self *boundedPeerClientKeyPinStore) prepareActivationWithLock(owner *deviceAuthPublicationGate) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.data == nil {
		return errPeerPinStoreClosed
	}
	if self.failure != nil {
		return self.failure
	}
	if self.owner != nil && self.owner != owner {
		return errPeerPinStoreSuperseded
	}
	if self.localState.peerPinStorePublishedGeneration > self.generation {
		return errPeerPinStoreSuperseded
	}
	clear(self.data.entries[:])
	self.data.count, self.data.signedSeen = 0, false
	self.stats.PeerCount = 0
	if err := self.loadWithLock(); err != nil {
		return err
	}
	return nil
}

// Caller retains localState.authStateLock from successful activation preparation.
// No fallible work remains when the pin and auth owners become visible together.
func (self *boundedPeerClientKeyPinStore) publishWithLock() {
	self.localState.peerPinStoreOwner = self
	self.localState.peerPinStorePublishedGeneration = self.generation
}

func (self *boundedPeerClientKeyPinStore) loadWithLock() error {
	// The private application directory and its parent are trusted and owned
	// by one LocalState. Never follow an untrusted leaf or wait on a FIFO. The
	// mobile opener also uses O_NOFOLLOW|O_NONBLOCK against leaf replacement.
	leaf, err := os.Lstat(self.path)
	if errors.Is(err, os.ErrNotExist) {
		// Only a genuinely absent leaf in an existing directory is fresh.
		// A dangling link or missing parent must not erase an earlier ratchet.
		if _, leafErr := os.Lstat(self.path); !errors.Is(leafErr, os.ErrNotExist) {
			return errPeerPinStoreIO
		}
		parent, parentErr := os.Stat(filepath.Dir(self.path))
		if parentErr != nil || !parent.IsDir() {
			return errPeerPinStoreIO
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %v", errPeerPinStoreIO, err)
	}
	if !leaf.Mode().IsRegular() {
		return errPeerPinStoreIO
	}
	file, err := openBoundedPeerPinFile(self.path)
	if err != nil {
		return fmt.Errorf("%w: %v", errPeerPinStoreIO, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("%w: %v", errPeerPinStoreIO, err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(leaf, info) {
		return errPeerPinStoreIO
	}
	if info.Size() > peerPinStoreMaxFileByteCount {
		return errPeerPinStoreOversize
	}
	loadByteCount := peerPinStoreLoadByteCount(info.Size())
	self.budget.Count(loadByteCount)
	defer self.budget.Uncount(loadByteCount)
	buffer, n, err := readBoundedPeerPinFile(file, info.Size())
	if err != nil {
		return err
	}
	defer clear(buffer[:n])
	encoded, err := compactBoundedPeerPinJSON(buffer[:n])
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	if err := self.decodeWithLock(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errPeerPinStoreCorrupt
	}
	// Recover the global ratchet from a complete pin left by an older writer
	// that crashed before its separate signed-history-latch write.
	self.data.signedSeen = self.data.signedSeen || self.data.count != 0
	return nil
}

// Reads the pin file into a buffer sized from its stat size, the load's input
// owner, and returns the buffer and the bytes read.
// A file that grew after its stat is read on up to one byte past the 128 KiB
// bound, as a fixed input owner of that size would read it, so a file over
// the bound is refused however it got there.
func readBoundedPeerPinFile(file *os.File, statByteCount int64) ([]byte, int, error) {
	buffer := make([]byte, min(max(0, statByteCount), peerPinStoreMaxFileByteCount)+1)
	n, err := io.ReadFull(file, buffer)
	if err == nil && len(buffer) <= peerPinStoreMaxFileByteCount {
		// the file is longer than its stat said: read on to the bound
		grown := make([]byte, peerPinStoreMaxFileByteCount+1)
		copy(grown, buffer[:n])
		clear(buffer[:n])
		buffer = grown
		var m int
		m, err = io.ReadFull(file, buffer[n:])
		n += m
	}
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		clear(buffer[:n])
		return nil, 0, fmt.Errorf("%w: %v", errPeerPinStoreIO, err)
	}
	if n > peerPinStoreMaxFileByteCount {
		clear(buffer[:n])
		return nil, 0, errPeerPinStoreOversize
	}
	return buffer, n, nil
}

// A legal 128-KiB file may put nearly all its whitespace inside one byte
// array. Feeding that token to json.Decoder doubles its scratch on each load.
// Validate first (so removing whitespace cannot repair malformed JSON), then
// compact in the already admitted input owner. No second output allocation.
func compactBoundedPeerPinJSON(data []byte) ([]byte, error) {
	depth, quoted, escaped := 0, false, false
	for _, value := range data {
		if quoted {
			if escaped {
				escaped = false
			} else if value == '\\' {
				escaped = true
			} else if value == '"' {
				quoted = false
			}
		} else {
			switch value {
			case '"':
				quoted = true
			case '{', '[':
				depth++
				// Store -> pins -> pin -> 32-byte array is the deepest schema.
				if depth > 4 {
					return nil, errPeerPinStoreCorrupt
				}
			case '}', ']':
				depth--
			}
		}
	}
	if !json.Valid(data) {
		return nil, errPeerPinStoreCorrupt
	}
	write := 0
	quoted, escaped = false, false
	for _, value := range data {
		if quoted {
			if escaped {
				escaped = false
			} else if value == '\\' {
				escaped = true
			} else if value == '"' {
				quoted = false
			}
		} else if value == '"' {
			quoted = true
		} else if value == ' ' || value == '\t' || value == '\r' || value == '\n' {
			continue
		}
		data[write] = value
		write++
	}
	return data[:write], nil
}

func pinJSONDelimiter(decoder *json.Decoder, want json.Delim) bool {
	token, err := decoder.Token()
	return err == nil && token == want
}

func (self *boundedPeerClientKeyPinStore) decodeWithLock(decoder *json.Decoder) error {
	if !pinJSONDelimiter(decoder, '{') {
		return errPeerPinStoreCorrupt
	}
	seen := uint8(0)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return errPeerPinStoreCorrupt
		}
		switch token {
		case "signed_history_seen":
			if seen&1 != 0 {
				return errPeerPinStoreCorrupt
			}
			seen |= 1
			value, err := decoder.Token()
			seenValue, ok := value.(bool)
			if err != nil || !ok {
				return errPeerPinStoreCorrupt
			}
			self.data.signedSeen = seenValue
		case "pins":
			if seen&2 != 0 || !pinJSONDelimiter(decoder, '{') {
				return errPeerPinStoreCorrupt
			}
			seen |= 2
			for decoder.More() {
				// Refuse before decoding/retaining an additional record.
				if self.data.count == peerPinStoreMaxPeerCount {
					return errPeerPinStoreCapacity
				}
				token, err := decoder.Token()
				key, ok := token.(string)
				if err != nil || !ok || len(key) > 36 {
					return errPeerPinStoreCorrupt
				}
				peer, err := connect.ParseId(key)
				if err != nil || peer.String() != key || self.indexWithLock(peer) >= 0 {
					return errPeerPinStoreCorrupt
				}
				pin, err := decodeBoundedPeerPin(decoder)
				if err != nil {
					return err
				}
				self.data.entries[self.data.count] = boundedPeerPinEntry{peer: peer, pin: pin}
				self.data.count++
			}
			if !pinJSONDelimiter(decoder, '}') {
				return errPeerPinStoreCorrupt
			}
		default:
			return errPeerPinStoreCorrupt
		}
	}
	if seen != 3 || !pinJSONDelimiter(decoder, '}') {
		return errPeerPinStoreCorrupt
	}
	self.stats.PeerCount = self.data.count
	return nil
}

func decodeBoundedPeerPin(decoder *json.Decoder) (connect.ClientKeyPin, error) {
	var pin connect.ClientKeyPin
	if !pinJSONDelimiter(decoder, '{') {
		return pin, errPeerPinStoreCorrupt
	}
	seen := uint8(0)
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return pin, errPeerPinStoreCorrupt
		}
		var bit uint8
		var value any
		switch field {
		case "domain_digest":
			bit, value = 1, (*boundedPinBytes)(&pin.DomainDigest)
		case "signer":
			bit = 2
		case "generation":
			bit, value = 4, (*boundedPinGeneration)(&pin.Generation)
		case "public_key":
			bit, value = 8, (*boundedPinBytes)(&pin.PublicKey)
		default:
			return pin, errPeerPinStoreCorrupt
		}
		if seen&bit != 0 {
			return pin, errPeerPinStoreCorrupt
		}
		if bit == 2 {
			// Keep signer strings in the outer decoder instead of borrowing a
			// nested scalar decoder and its per-decoder string cache.
			token, err := decoder.Token()
			signer, ok := token.(string)
			if err != nil || !ok || len(signer) != 2+2*len(pin.Signer) || signer[0] != '0' || signer[1] != 'x' {
				return pin, errPeerPinStoreCorrupt
			}
			if _, err := hex.Decode(pin.Signer[:], []byte(signer[2:])); err != nil {
				return pin, errPeerPinStoreCorrupt
			}
		} else if decoder.Decode(value) != nil {
			return pin, errPeerPinStoreCorrupt
		}
		seen |= bit
	}
	if seen != 15 || !pinJSONDelimiter(decoder, '}') {
		return pin, errPeerPinStoreCorrupt
	}
	return pin, nil
}

// json's fixed-array decoder silently pads short arrays, drops extra entries,
// and accepts null. Identity material needs exactly 32 actual byte values.
// UnmarshalJSON borrows the decoder's already bounded token, without scratch.
type boundedPinBytes [32]byte

func (self *boundedPinBytes) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) < 2 || data[0] != '[' || data[len(data)-1] != ']' {
		return errPeerPinStoreCorrupt
	}
	data = data[1 : len(data)-1]
	for i := range self {
		field := data
		comma := bytes.IndexByte(data, ',')
		if i < len(self)-1 {
			if comma < 0 {
				return errPeerPinStoreCorrupt
			}
			field, data = data[:comma], data[comma+1:]
		} else if comma >= 0 {
			return errPeerPinStoreCorrupt
		}
		value, err := strconv.ParseUint(string(bytes.TrimSpace(field)), 10, 8)
		if err != nil {
			return errPeerPinStoreCorrupt
		}
		self[i] = byte(value)
	}
	return nil
}

type boundedPinGeneration uint64

func (self *boundedPinGeneration) UnmarshalJSON(data []byte) error {
	value, err := strconv.ParseUint(string(data), 10, 64)
	if err != nil {
		return errPeerPinStoreCorrupt
	}
	*self = boundedPinGeneration(value)
	return nil
}

func (self *boundedPeerClientKeyPinStore) indexWithLock(peer connect.Id) int {
	for i := 0; i < self.data.count; i++ {
		if self.data.entries[i].peer == peer {
			return i
		}
	}
	return -1
}

func (self *boundedPeerClientKeyPinStore) checkWithLock() error {
	if self.data == nil {
		return errPeerPinStoreClosed
	}
	if self.failure != nil {
		return self.failure
	}
	if self.localState.peerPinStoreOwner != self {
		return errPeerPinStoreSuperseded
	}
	if self.owner != nil && self.localState.deviceAuthOwner != self.owner {
		return errPeerPinStoreSuperseded
	}
	return nil
}

// Reads peer evidence and the global ratchet under the same live-owner fence.
func (self *boundedPeerClientKeyPinStore) ReadPeerClientKeyPinSnapshot(peer connect.Id) (connect.ClientKeyPinSnapshot, error) {
	self.localState.authStateLock.Lock()
	defer self.localState.authStateLock.Unlock()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := self.checkWithLock(); err != nil {
		self.stats.StateFailures++
		return connect.ClientKeyPinSnapshot{}, err
	}
	return self.snapshotWithLock(peer), nil
}

// Callers hold both authStateLock and stateLock after checking the live owner.
func (self *boundedPeerClientKeyPinStore) snapshotWithLock(peer connect.Id) connect.ClientKeyPinSnapshot {
	snapshot := connect.ClientKeyPinSnapshot{SignedHistorySeen: self.data.signedSeen}
	if i := self.indexWithLock(peer); i >= 0 {
		snapshot.Pin, snapshot.Pinned = self.data.entries[i].pin, true
	}
	return snapshot
}

// A stale verification result requests retry without changing state. A nil
// next pin admits fallback only against the same peer pin and global latch.
// Non-nil pins must be fully verified against expected and the caller's signer
// policy before this conditional path may persist a forward signer transition.
func (self *boundedPeerClientKeyPinStore) CompareAndSwapPeerClientKeyPin(peer connect.Id, expected connect.ClientKeyPinSnapshot, nextPin *connect.ClientKeyPin) (bool, error) {
	self.localState.authStateLock.Lock()
	defer self.localState.authStateLock.Unlock()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := self.checkWithLock(); err != nil {
		self.stats.StateFailures++
		return false, err
	}
	if self.snapshotWithLock(peer) != expected {
		return false, nil
	}
	if nextPin == nil {
		// an admission against the unchanged pin is a use: the peer becomes
		// the most recent entry (in memory; the next write persists the order)
		if i := self.indexWithLock(peer); 0 <= i {
			self.moveToEndWithLock(i)
		}
		return true, nil
	}
	if err := self.commitPeerClientKeyPinWithLock(peer, *nextPin, true); err != nil {
		return false, err
	}
	return true, nil
}

// Moves entry i to the end, the most recent place, keeping the others' order.
func (self *boundedPeerClientKeyPinStore) moveToEndWithLock(i int) {
	entry := self.data.entries[i]
	copy(self.data.entries[i:self.data.count-1], self.data.entries[i+1:self.data.count])
	self.data.entries[self.data.count-1] = entry
}

// Preserves the checked compatibility API without splitting snapshot evidence.
func (self *boundedPeerClientKeyPinStore) GetPeerClientKeyPinChecked(peer connect.Id) (connect.ClientKeyPin, bool, error) {
	snapshot, err := self.ReadPeerClientKeyPinSnapshot(peer)
	return snapshot.Pin, snapshot.Pinned, err
}

func (self *boundedPeerClientKeyPinStore) GetPeerClientKeyPin(peer connect.Id) (connect.ClientKeyPin, bool) {
	pin, found, _ := self.GetPeerClientKeyPinChecked(peer)
	return pin, found
}

func (self *boundedPeerClientKeyPinStore) CommitPeerClientKeyPin(peer connect.Id, pin connect.ClientKeyPin) error {
	self.localState.authStateLock.Lock()
	defer self.localState.authStateLock.Unlock()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := self.checkWithLock(); err != nil {
		self.stats.StateFailures++
		return err
	}
	return self.commitPeerClientKeyPinWithLock(peer, pin, false)
}

// The live owner and its exact snapshot remain locked through durable commit.
// The committed peer becomes the most recent entry; a new peer in a full store
// evicts the least recent one (see boundedPeerPinData). A failed write changes
// nothing, so it never drops a pin.
func (self *boundedPeerClientKeyPinStore) commitPeerClientKeyPinWithLock(peer connect.Id, pin connect.ClientKeyPin, allowSignerRotation bool) error {
	i := self.indexWithLock(peer)
	evict := -1
	if i < 0 && self.data.count == peerPinStoreMaxPeerCount {
		evict = 0
	}
	if i >= 0 {
		previous := self.data.entries[i].pin
		if !peerClientKeyPinCanAdvance(previous, pin, allowSignerRotation) {
			self.stats.RollbackRefusals++
			return errPeerPinStoreRollback
		}
	}
	if err := self.persistWithLock(peer, pin, i, evict, true); err != nil {
		self.stats.PersistenceFailures++
		self.failure = errPeerPinStoreIO
		return errPeerPinStoreIO
	}
	if 0 <= i {
		self.moveToEndWithLock(i)
	} else {
		if 0 <= evict {
			copy(self.data.entries[evict:self.data.count-1], self.data.entries[evict+1:self.data.count])
			self.data.count--
			self.stats.Evictions++
		}
		self.data.count++
	}
	self.data.entries[self.data.count-1] = boundedPeerPinEntry{peer: peer, pin: pin}
	self.data.signedSeen = true
	self.stats.PeerCount = self.data.count
	return nil
}

func (self *boundedPeerClientKeyPinStore) SetPeerClientKeyPin(peer connect.Id, pin connect.ClientKeyPin) {
	_ = self.CommitPeerClientKeyPin(peer, pin)
}

func (self *boundedPeerClientKeyPinStore) SignedHistorySeen() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.data != nil && self.data.signedSeen
}

func (self *boundedPeerClientKeyPinStore) SetSignedHistorySeen() {
	self.localState.authStateLock.Lock()
	defer self.localState.authStateLock.Unlock()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.checkWithLock() != nil || self.data.signedSeen {
		return
	}
	if err := self.persistWithLock(connect.Id{}, connect.ClientKeyPin{}, -1, -1, false); err != nil {
		self.stats.PersistenceFailures++
		self.failure = errPeerPinStoreIO
		return
	}
	self.data.signedSeen = true
}

func appendPinBytesJSON(dst []byte, value []byte) []byte {
	dst = append(dst, '[')
	for i, b := range value {
		if i != 0 {
			dst = append(dst, ',')
		}
		dst = strconv.AppendUint(dst, uint64(b), 10)
	}
	return append(dst, ']')
}

func appendBoundedPeerPin(dst []byte, entry boundedPeerPinEntry) []byte {
	dst = append(dst, '"')
	dst = append(dst, entry.peer.String()...)
	dst = append(dst, `":{"domain_digest":`...)
	dst = appendPinBytesJSON(dst, entry.pin.DomainDigest[:])
	dst = append(dst, `,"signer":"0x`...)
	dst = hex.AppendEncode(dst, entry.pin.Signer[:])
	dst = append(dst, '"')
	dst = append(dst, `,"generation":`...)
	dst = strconv.AppendUint(dst, entry.pin.Generation, 10)
	dst = append(dst, `,"public_key":`...)
	dst = appendPinBytesJSON(dst, entry.pin.PublicKey[:])
	return append(dst, '}')
}

// Writes the store as it will be after the commit, least recent first: every
// entry but replace (the committed peer's old place) and evict, then the
// committed pin last when hasPin. Negative indexes name no entry.
func (self *boundedPeerClientKeyPinStore) persistWithLock(peer connect.Id, pin connect.ClientKeyPin, replace int, evict int, hasPin bool) error {
	// the output owner, sized to the entries written: each is under 512
	// bytes with its comma, so append never grows it
	entryCount := self.data.count
	if hasPin {
		entryCount += 1
	}
	const header = `{"signed_history_seen":true,"pins":{`
	bufferByteCount := min(peerPinStoreMaxFileByteCount, len(header)+entryCount*(512+1)+2)
	commitByteCount := peerPinStoreCommitByteCount(bufferByteCount, entryCount)
	self.budget.Count(commitByteCount)
	defer self.budget.Uncount(commitByteCount)
	buffer := make([]byte, 0, bufferByteCount)
	buffer = append(buffer, header...)
	written := 0
	write := func(entry boundedPeerPinEntry) error {
		// A canonical entry is <512 bytes even with every byte 255 and a
		// maximum uint64 generation. Never allow append to grow this owner.
		if len(buffer)+512+3 > peerPinStoreMaxFileByteCount {
			return errPeerPinStoreOversize
		}
		if written != 0 {
			buffer = append(buffer, ',')
		}
		buffer = appendBoundedPeerPin(buffer, entry)
		written++
		return nil
	}
	for i := 0; i < self.data.count; i++ {
		if i == replace || i == evict {
			continue
		}
		if err := write(self.data.entries[i]); err != nil {
			return err
		}
	}
	if hasPin {
		if err := write(boundedPeerPinEntry{peer: peer, pin: pin}); err != nil {
			return err
		}
	}
	buffer = append(buffer, '}', '}')
	defer clear(buffer)
	return persistPeerClientKeyPinsWithLock(self.path, buffer, self.durableRename, self.testingCommitStep)
}

func (self *boundedPeerClientKeyPinStore) Stats() boundedPeerPinStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stats
}

func (self *boundedPeerClientKeyPinStore) Close() {
	if self == nil {
		return
	}
	self.localState.authStateLock.Lock()
	defer self.localState.authStateLock.Unlock()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.data == nil {
		return
	}
	self.data = nil
	self.stats.PeerCount = 0
	self.testingCommitStep = nil
	if self.localState.peerPinStoreOwner == self {
		self.localState.peerPinStoreOwner = nil
	}
	self.budget.Release(peerPinStoreMemoryByteCount)
}
