//go:build !sidecar_page

package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	secp "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk/sn/evm"
	"github.com/urnetwork/sdk/sn/merkle"
)

// Claims are direct between this device and the STSettlementVault: the
// entitlement and claimed flags are read from the vault over JSON-RPC, the
// network's leaf and Merkle proof come from the payout artifact published
// under the content hash the chain recorded (verified against the vault's
// payout root), and the claim transaction is signed here with the device gas
// key and sent to the chain endpoint. No URnetwork api is involved at claim
// time.
//
// These are the v1 claims, and v1 ends at the pool's switch to settlement
// v2: from vault2's pools(noId).firstEpoch on, v2 settles every epoch and the
// v1 driver closes and commits nothing for the pool (sn VERSION2-FINAL.md
// SV-4), except the one-time carry sweep (§16). The sweep's v1 root is a
// single leaf that pays vault2's own coldkey, and its artifact hash names a
// sweep record, a ledger object, not a payout list. So no claimant has a v1
// share from the first v2 epoch on, and v1 epochs are read only before it
// (firstV2Epoch); a claimant's later earnings are its v2 account
// (sn_ledger.go). Without vault2 configured, or when its pool cannot be read,
// the switch is unknown and every epoch is read as v1.
//
// The artifact host answers 404 for a hash it holds no payout artifact
// under. That is final for the hash, which is content addressed: the epoch
// holds no share this device can show, so it lists as an epoch without a
// share, never as an open error, and the hash is not asked for again while
// the artifact store lives. Any other failure to read an artifact is
// transient: the epoch stays open, and the next read asks again.

// SnEpochClaim.Status values.
const (
	SnClaimStatusOpen         = "open"          // epoch funded/in flight, not finalized yet
	SnClaimStatusClaimable    = "claimable"     // finalized, proof verified, unclaimed, not expired
	SnClaimStatusClaimed      = "claimed"       // leaf already claimed on chain
	SnClaimStatusExpired      = "expired"       // claim window passed (or funds carried)
	SnClaimStatusNotFinalized = "not-finalized" // no record / root missed
)

const (
	snRpcBatchSize         = 40
	snClaimReceiptPoll     = 3 * time.Second
	snClaimReceiptTimeout  = 4 * time.Minute
	snClaimsTimeout        = 2 * time.Minute
	snClaimTimeout         = 6 * time.Minute
	snArtifactMaxBytes     = 32 << 20
	snArtifactFetchTimeout = 60 * time.Second
	// artifacts are served by the URnetwork api host by convention when no
	// ArtifactBaseUrl is configured and no network space is available
	snDefaultArtifactBaseUrl = "https://api.bringyour.com"
	// the subtensor block cadence (the server's st block_seconds default); the
	// epoch schedule dates its block heights from the head block at this rate
	snBlockSeconds = 12
)

// SnEpochClaim is one epoch's entitlement for the connected coldkey.
type SnEpochClaim struct {
	Epoch    int64 `json:"epoch"`
	ShareBps int64 `json:"share_bps"`
	// entitlement total × share / 10000, in rao
	AmountRao      int64  `json:"amount_rao"`
	Status         string `json:"status"`
	ClaimOpenBlock int64  `json:"claim_open_block"`
	ExpiryBlock    int64  `json:"expiry_block"`
	// last known claim tx for this epoch sent from this device, "" if none
	TxHash       string `json:"tx_hash,omitempty"`
	PayoutRoot   string `json:"payout_root,omitempty"`
	ArtifactHash string `json:"artifact_hash,omitempty"`
	// why the epoch is not claimable when the status alone does not say
	Message string `json:"message,omitempty"`
}

type SnEpochClaimList struct {
	exportedList[*SnEpochClaim]
}

func NewSnEpochClaimList() *SnEpochClaimList {
	return &SnEpochClaimList{
		exportedList: *newExportedList[*SnEpochClaim](),
	}
}

// When the current epoch settles, read from the coordinator's policy for it
// (policyAt) so it follows the chain's cadence (WHITEPAPER §5.2): the epoch
// ends, its claims open the finalize offset after the close, and a share left
// unclaimed expires at the end of epoch + claim TTL + grace. The heights are
// exact; the millis date them from the head block's timestamp at
// snBlockSeconds per block.
type SnEpochSchedule struct {
	Epoch       int64 `json:"epoch"`
	EpochBlocks int64 `json:"epoch_blocks"`
	// blocks from an epoch's close until its claims open
	ClaimOpenOffsetBlocks int64 `json:"claim_open_offset_blocks"`
	// epochs a share stays claimable after its own, then the grace epochs
	ClaimTtlEpochs   int64 `json:"claim_ttl_epochs"`
	ClaimGraceEpochs int64 `json:"claim_grace_epochs"`
	EndBlock         int64 `json:"end_block"`
	ClaimOpenBlock   int64 `json:"claim_open_block"`
	ExpiryBlock      int64 `json:"expiry_block"`
	HeadBlock        int64 `json:"head_block"`
	HeadMillis       int64 `json:"head_millis"`
	EndMillis        int64 `json:"end_millis"`
	ClaimOpenMillis  int64 `json:"claim_open_millis"`
	ExpiryMillis     int64 `json:"expiry_millis"`
}

type SnClaimsResult struct {
	Claims            *SnEpochClaimList `json:"claims"`
	TotalClaimableRao int64             `json:"total_claimable_rao"`
	CurrentEpoch      int64             `json:"current_epoch"`
	BlockNumber       int64             `json:"block_number"`
	ColdkeySs58       string            `json:"coldkey_ss58,omitempty"`
	// the current epoch's schedule; nil when the policy could not be read
	Schedule *SnEpochSchedule `json:"schedule,omitempty"`
	Error    *SnError         `json:"error,omitempty"`
}

type SnClaimsCallback connect.ApiCallback[*SnClaimsResult]

// SnClaimCallback receives the progress of SnClaim. Failed messages start
// with an SnErrorCode* value followed by ": detail".
type SnClaimCallback interface {
	Sent(epoch int64, txHash string)
	Confirmed(epoch int64, txHash string, amountRao int64)
	Failed(epoch int64, message string)
	Done()
}

// SnUnsignedTx is a claim transaction for an external signer.
type SnUnsignedTx struct {
	Epoch   int64  `json:"epoch"`
	ChainId int64  `json:"chain_id"`
	To      string `json:"to"`
	// 0x hex calldata
	Data string `json:"data"`
	// decimal wei, always "0"
	Value     string `json:"value"`
	AmountRao int64  `json:"amount_rao"`
	// the gas limit to sign with, snClaimGasFloor (2,700,000): below it the
	// vault accepts the claim but defers its payment, and a signer's own
	// estimate finds that
	Gas int64 `json:"gas"`
}

type SnUnsignedTxList struct {
	exportedList[*SnUnsignedTx]
}

func NewSnUnsignedTxList() *SnUnsignedTxList {
	return &SnUnsignedTxList{
		exportedList: *newExportedList[*SnUnsignedTx](),
	}
}

// payout artifact (sn/payoutartifact canonical json)

type snPayoutLeaf struct {
	Index    uint64     `json:"index"`
	ClientID [16]byte   `json:"allocation_client_id"`
	Coldkey  [32]byte   `json:"coldkey"`
	ShareBPS uint64     `json:"share_bps"`
	Proof    [][32]byte `json:"proof"`
}

type snPayoutArtifact struct {
	Schema          string         `json:"schema"`
	ChainID         uint64         `json:"chain_id"`
	Netuid          uint64         `json:"netuid"`
	Coordinator     string         `json:"coordinator"`
	SettlementVault string         `json:"settlement_vault"`
	Epoch           uint64         `json:"epoch"`
	NoID            uint64         `json:"no_id"`
	Leaves          []snPayoutLeaf `json:"leaves"`
	PayoutRoot      [32]byte       `json:"payout_root"`
	SharesTotalBPS  uint64         `json:"shares_total_bps"`
	ContentHash     string         `json:"content_hash"`
}

type snArtifactFetcher func(ctx context.Context, url string) ([]byte, error)

// Verified artifacts by content hash, and the hashes the artifact host
// answered 404 for, which are final (errSnArtifactNotPublished).
type snArtifactStore interface {
	get(hashHex string) []byte
	put(hashHex string, raw []byte)
	notPublished(hashHex string) bool
	putNotPublished(hashHex string)
}

// Safe for concurrent use.
type snMemoryArtifactStore struct {
	stateLock          sync.Mutex
	artifacts          map[string][]byte
	notPublishedHashes map[string]bool
}

func newSnMemoryArtifactStore() *snMemoryArtifactStore {
	return &snMemoryArtifactStore{
		artifacts:          map[string][]byte{},
		notPublishedHashes: map[string]bool{},
	}
}

func (self *snMemoryArtifactStore) get(hashHex string) []byte {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.artifacts[hashHex]
}

func (self *snMemoryArtifactStore) put(hashHex string, raw []byte) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.artifacts[hashHex] = raw
}

func (self *snMemoryArtifactStore) notPublished(hashHex string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.notPublishedHashes[hashHex]
}

func (self *snMemoryArtifactStore) putNotPublished(hashHex string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.notPublishedHashes[hashHex] = true
}

// snLocalArtifactStore keeps verified artifacts in memory and on disk
// (content addressed, so they never go stale). A 404 is kept in memory only,
// for the device's life: a later process asks once more, so a payout list
// the operator publishes late is still found.
type snLocalArtifactStore struct {
	localState *LocalState
	memory     *snMemoryArtifactStore
}

func (self *snLocalArtifactStore) notPublished(hashHex string) bool {
	return self.memory.notPublished(hashHex)
}

func (self *snLocalArtifactStore) putNotPublished(hashHex string) {
	self.memory.putNotPublished(hashHex)
}

func (self *snLocalArtifactStore) get(hashHex string) []byte {
	if raw := self.memory.get(hashHex); raw != nil {
		return raw
	}
	if self.localState != nil {
		if raw := self.localState.getSnArtifact(hashHex); raw != nil {
			self.memory.put(hashHex, raw)
			return raw
		}
	}
	return nil
}

func (self *snLocalArtifactStore) put(hashHex string, raw []byte) {
	self.memory.put(hashHex, raw)
	if self.localState != nil {
		_ = self.localState.setSnArtifact(hashHex, raw)
	}
}

func snHttpFetch(ctx context.Context, url string) ([]byte, error) {
	return snHttpGet(ctx, url, "the payout artifact")
}

// snHttpGet's answer with a status other than 2xx; what names the document.
type snHttpStatusError struct {
	statusCode int
	what       string
}

func (self *snHttpStatusError) Error() string {
	return fmt.Sprintf("http %d fetching %s", self.statusCode, self.what)
}

// Reports a 404 answer: snHttpGet's, or the api transport's
// connect.HttpStatusError, which the device rpc also carries from the
// extension to the app.
func snHttpNotFound(err error) bool {
	var plainErr *snHttpStatusError
	if errors.As(err, &plainErr) {
		return plainErr.statusCode == http.StatusNotFound
	}
	var apiErr *connect.HttpStatusError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// snHttpGet reads a public document without credentials; what names the
// document in the error for a status other than 2xx (snHttpStatusError). The
// documents come from the operator's api host, so a native build dials it
// outside this process's tunnel (snHttpClient).
func snHttpGet(ctx context.Context, url string, what string) ([]byte, error) {
	client, release := snHttpClient()
	defer release()
	return snHttpGetWithClient(ctx, client, url, what)
}

func snHttpGetWithClient(ctx context.Context, client *http.Client, url string, what string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, &snHttpStatusError{statusCode: res.StatusCode, what: what}
	}
	return io.ReadAll(io.LimitReader(res.Body, snArtifactMaxBytes))
}

// snArtifactUnsignedBytes rebuilds the bytes the artifact content hash covers:
// the canonical json with signer, content_hash and signature zeroed
// (sn/payoutartifact.unsignedBytes), without needing the full struct.
func snArtifactUnsignedBytes(raw []byte) ([]byte, error) {
	replacements := map[string]string{
		"signer":       `"0x0000000000000000000000000000000000000000"`,
		"content_hash": `""`,
		"signature":    `""`,
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("payout artifact is not a json object")
	}
	out := make([]byte, 0, len(raw))
	last := int64(0)
	depth := 1
	expectKey := true
	replaced := 0
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("payout artifact json: %w", err)
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 1 {
					expectKey = true
				}
			}
		case string:
			if depth != 1 {
				continue
			}
			if !expectKey {
				expectKey = true
				continue
			}
			expectKey = false
			replacement, ok := replacements[t]
			if !ok {
				continue
			}
			keyEnd := dec.InputOffset()
			valueTok, err := dec.Token()
			if err != nil {
				return nil, fmt.Errorf("payout artifact json: %w", err)
			}
			if _, ok := valueTok.(string); !ok {
				return nil, fmt.Errorf("payout artifact %s is not a string", t)
			}
			valueEnd := dec.InputOffset()
			valueStart := keyEnd
			for valueStart < valueEnd {
				c := raw[valueStart]
				if c == ':' || c == ' ' || c == '\n' || c == '\r' || c == '\t' {
					valueStart++
					continue
				}
				break
			}
			out = append(out, raw[last:valueStart]...)
			out = append(out, replacement...)
			last = valueEnd
			replaced++
			expectKey = true
		default:
			if depth == 1 {
				expectKey = true
			}
		}
	}
	if replaced != len(replacements) {
		return nil, errors.New("payout artifact is missing signer, content_hash or signature")
	}
	out = append(out, raw[last:]...)
	return out, nil
}

// snParsePayoutArtifact verifies the content hash against the on-chain
// artifact hash and the artifact identity against the entitlement.
func snParsePayoutArtifact(raw []byte, wantHash [32]byte, epoch int64, noId *big.Int, payoutRoot [32]byte) (*snPayoutArtifact, error) {
	raw = bytes.TrimSpace(raw)
	unsigned, err := snArtifactUnsignedBytes(raw)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(unsigned)
	if wantHash != ([32]byte{}) && sum != wantHash {
		return nil, errors.New("payout artifact content hash does not match the chain")
	}
	var artifact snPayoutArtifact
	if err := json.Unmarshal(raw, &artifact); err != nil {
		return nil, fmt.Errorf("payout artifact: %w", err)
	}
	if !strings.EqualFold(artifact.ContentHash, "sha256:"+hex.EncodeToString(sum[:])) {
		return nil, errors.New("payout artifact content hash field does not match its bytes")
	}
	if int64(artifact.Epoch) != epoch {
		return nil, fmt.Errorf("payout artifact is for epoch %d, want %d", artifact.Epoch, epoch)
	}
	if noId != nil && new(big.Int).SetUint64(artifact.NoID).Cmp(noId) != 0 {
		return nil, errors.New("payout artifact is for another network operator")
	}
	if payoutRoot != ([32]byte{}) && artifact.PayoutRoot != payoutRoot {
		return nil, errors.New("payout artifact root does not match the vault")
	}
	return &artifact, nil
}

// engine

type snClaimPlan struct {
	epoch    int64
	shareBps *big.Int
	proof    [][32]byte
	amount   *big.Int
	claim    *SnEpochClaim
}

type snClaimEngine struct {
	settings    *SnChainSettings
	client      *evm.Client
	chainId     *big.Int
	coldkeySs58 string
	coldkey     [32]byte
	vault       [20]byte
	// the settlement v2 vault whose pool dates the end of v1; zero when none
	// is configured
	vault2          [20]byte
	coordinator     [20]byte
	noId            *big.Int
	artifactBaseUrl string
	fetch           snArtifactFetcher
	store           snArtifactStore
	txHashes        map[int64]string
	onSent          func(epoch int64, txHash string)
}

func newSnClaimEngine(settings *SnChainSettings, coldkeySs58 string, artifactBaseUrl string, fetch snArtifactFetcher, store snArtifactStore, txHashes map[int64]string) (*snClaimEngine, *SnError) {
	if err := settings.validate(); err != nil {
		return nil, newSnError(SnErrorCodeChainNotConfigured, err.Error())
	}
	coldkey, err := snColdkeyBytes(coldkeySs58)
	if err != nil {
		return nil, newSnError(SnErrorCodeInvalidAddress, err.Error())
	}
	vault, _ := settings.vault()
	// an unset or unparsable v2 vault leaves the switch from v1 unknown
	vault2, vault2Err := settings.vault2()
	if vault2Err != nil {
		vault2 = [20]byte{}
	}
	coordinator, _ := settings.coordinator()
	noId, _ := settings.noId()
	if artifactBaseUrl == "" {
		artifactBaseUrl = settings.ArtifactBaseUrl
	}
	if artifactBaseUrl == "" {
		artifactBaseUrl = snDefaultArtifactBaseUrl
	}
	if store == nil {
		store = newSnMemoryArtifactStore()
	}
	if fetch == nil {
		fetch = snHttpFetch
	}
	if txHashes == nil {
		txHashes = map[int64]string{}
	}
	return &snClaimEngine{
		settings:        settings,
		client:          settings.chainClient(),
		chainId:         big.NewInt(settings.ChainId),
		coldkeySs58:     strings.TrimSpace(coldkeySs58),
		coldkey:         coldkey,
		vault:           vault,
		vault2:          vault2,
		coordinator:     coordinator,
		noId:            noId,
		artifactBaseUrl: strings.TrimSuffix(artifactBaseUrl, "/"),
		fetch:           fetch,
		store:           store,
		txHashes:        txHashes,
	}, nil
}

func (self *snClaimEngine) currentEpoch(ctx context.Context) (int64, error) {
	ret, err := self.client.EthCall(ctx, self.coordinator, evm.PackCurrentEpoch())
	if err != nil {
		return 0, err
	}
	v, err := evm.DecodeUint(ret)
	if err != nil {
		return 0, err
	}
	if !v.IsInt64() {
		return 0, errors.New("current epoch overflows int64")
	}
	return v.Int64(), nil
}

// The epoch from which settlement v2 settles the pool, read from vault2's
// pools(noId), as STSettlement2.settlementAt and the monitor's cutover
// (server monitor SIGNALS.md §22.7) read it. The first epoch is set once, when
// the pool registers. false when no v2 vault is configured, the pool is not
// registered, or the read fails or does not decode: the switch is unknown, and
// every epoch is read as v1.
func (self *snClaimEngine) firstV2Epoch(ctx context.Context) (int64, bool) {
	if self.vault2 == ([20]byte{}) || !self.noId.IsUint64() {
		return 0, false
	}
	ret, err := self.client.EthCall(ctx, self.vault2, evm.PackVault2Pools(self.noId.Uint64()))
	if err != nil {
		return 0, false
	}
	pool, err := evm.DecodeVault2Pool(ret)
	if err != nil || !pool.Registered || pool.FirstEpoch == 0 || uint64(math.MaxInt64) < pool.FirstEpoch {
		return 0, false
	}
	return int64(pool.FirstEpoch), true
}

func (self *snClaimEngine) entitlements(ctx context.Context, epochs []int64) (map[int64]*evm.Entitlement, error) {
	out := map[int64]*evm.Entitlement{}
	for start := 0; start < len(epochs); start += snRpcBatchSize {
		end := min(start+snRpcBatchSize, len(epochs))
		datas := make([][]byte, 0, end-start)
		for _, epoch := range epochs[start:end] {
			data, err := evm.PackEntitlement(big.NewInt(epoch), self.noId)
			if err != nil {
				return nil, err
			}
			datas = append(datas, data)
		}
		rets, errs, err := self.client.EthCallBatch(ctx, self.vault, datas)
		if err != nil {
			return nil, err
		}
		for i, epoch := range epochs[start:end] {
			if errs[i] != nil {
				return nil, errs[i]
			}
			ent, err := evm.DecodeEntitlement(rets[i])
			if err != nil {
				return nil, err
			}
			out[epoch] = ent
		}
	}
	return out, nil
}

func (self *snClaimEngine) claimedFlags(ctx context.Context, epochs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	key, err := evm.ClaimKey(self.noId, self.coldkey)
	if err != nil {
		return nil, err
	}
	for start := 0; start < len(epochs); start += snRpcBatchSize {
		end := min(start+snRpcBatchSize, len(epochs))
		datas := make([][]byte, 0, end-start)
		for _, epoch := range epochs[start:end] {
			data, err := evm.PackLeafClaimed(big.NewInt(epoch), key)
			if err != nil {
				return nil, err
			}
			datas = append(datas, data)
		}
		rets, errs, err := self.client.EthCallBatch(ctx, self.vault, datas)
		if err != nil {
			return nil, err
		}
		for i, epoch := range epochs[start:end] {
			if errs[i] != nil {
				return nil, errs[i]
			}
			claimed, err := evm.DecodeBool(rets[i])
			if err != nil {
				return nil, err
			}
			out[epoch] = claimed
		}
	}
	return out, nil
}

func (self *snClaimEngine) artifactUrl(hash [32]byte) string {
	return fmt.Sprintf("%s/sn/artifact?hash=sha256:%s", self.artifactBaseUrl, hex.EncodeToString(hash[:]))
}

// The artifact host's 404 for the chain's artifact hash: no payout list is
// stored under it, which is final for the hash.
var errSnArtifactNotPublished = errors.New("no payout list is published under the chain's artifact hash")

// Reads the epoch's payout artifact from the store, else from the artifact
// host. A 404 is errSnArtifactNotPublished, kept in the store so the hash is
// not asked for again; any other failure is transient and returned as it is.
func (self *snClaimEngine) artifact(ctx context.Context, hash [32]byte, epoch int64, payoutRoot [32]byte) (*snPayoutArtifact, error) {
	if hash == ([32]byte{}) {
		return nil, errors.New("the chain has no artifact hash for this epoch yet")
	}
	hashHex := hex.EncodeToString(hash[:])
	if raw := self.store.get(hashHex); raw != nil {
		if artifact, err := snParsePayoutArtifact(raw, hash, epoch, self.noId, payoutRoot); err == nil {
			return artifact, nil
		}
	}
	if self.store.notPublished(hashHex) {
		return nil, errSnArtifactNotPublished
	}
	fetchCtx, cancel := context.WithTimeout(ctx, snArtifactFetchTimeout)
	defer cancel()
	raw, err := self.fetch(fetchCtx, self.artifactUrl(hash))
	if snHttpNotFound(err) {
		self.store.putNotPublished(hashHex)
		return nil, errSnArtifactNotPublished
	}
	if err != nil {
		return nil, err
	}
	artifact, err := snParsePayoutArtifact(raw, hash, epoch, self.noId, payoutRoot)
	if err != nil {
		return nil, err
	}
	self.store.put(hashHex, bytes.TrimSpace(raw))
	return artifact, nil
}

func (self *snClaimEngine) leafFor(artifact *snPayoutArtifact) *snPayoutLeaf {
	for i := range artifact.Leaves {
		if artifact.Leaves[i].Coldkey == self.coldkey {
			return &artifact.Leaves[i]
		}
	}
	return nil
}

// views resolves the claim rows and plans for the epochs. block is the
// current chain block; currentEpoch the coordinator's current epoch.
func (self *snClaimEngine) views(ctx context.Context, epochs []int64, block uint64, currentEpoch int64) ([]*SnEpochClaim, map[int64]*snClaimPlan, error) {
	ents, err := self.entitlements(ctx, epochs)
	if err != nil {
		return nil, nil, err
	}
	var finalized []int64
	for _, epoch := range epochs {
		if ent := ents[epoch]; ent != nil && ent.Status == evm.StatusFinalized {
			finalized = append(finalized, epoch)
		}
	}
	claimed := map[int64]bool{}
	if len(finalized) > 0 {
		claimed, err = self.claimedFlags(ctx, finalized)
		if err != nil {
			return nil, nil, err
		}
	}
	claims := []*SnEpochClaim{}
	plans := map[int64]*snClaimPlan{}
	for _, epoch := range epochs {
		ent := ents[epoch]
		if ent == nil {
			continue
		}
		txHash := self.txHashes[epoch]
		recent := epoch >= currentEpoch-2
		claim := &SnEpochClaim{
			Epoch:       epoch,
			ExpiryBlock: int64(ent.ExpiryBlock),
			TxHash:      txHash,
		}
		if ent.PayoutRoot != ([32]byte{}) {
			claim.PayoutRoot = "0x" + hex.EncodeToString(ent.PayoutRoot[:])
		}
		if ent.ArtifactHash != ([32]byte{}) {
			claim.ArtifactHash = "sha256:" + hex.EncodeToString(ent.ArtifactHash[:])
		}
		switch ent.Status {
		case evm.StatusFinalized:
			artifact, err := self.artifact(ctx, ent.ArtifactHash, epoch, ent.PayoutRoot)
			if errors.Is(err, errSnArtifactNotPublished) {
				// final: no share of this coldkey can be shown, as with no share
				if txHash == "" {
					continue
				}
				claim.Status = SnClaimStatusNotFinalized
				claim.Message = "no payout list is published for this epoch"
				claims = append(claims, claim)
				continue
			}
			if err != nil {
				if !recent && txHash == "" {
					continue
				}
				claim.Status = SnClaimStatusOpen
				claim.Message = SnErrorCodeArtifactUnavailable + ": " + err.Error()
				claims = append(claims, claim)
				continue
			}
			leaf := self.leafFor(artifact)
			if leaf == nil {
				// no share for this coldkey in this epoch
				if txHash == "" {
					continue
				}
				claim.Status = SnClaimStatusNotFinalized
				claim.Message = "no share in this epoch"
				claims = append(claims, claim)
				continue
			}
			shareBps := new(big.Int).SetUint64(leaf.ShareBPS)
			claim.ShareBps = int64(leaf.ShareBPS)
			if !merkle.Verify(ent.PayoutRoot, merkle.PayoutLeaf(self.coldkey, shareBps), leaf.Proof) {
				claim.Status = SnClaimStatusOpen
				claim.Message = SnErrorCodeProofMismatch + ": the published proof does not verify against the vault root"
				claims = append(claims, claim)
				continue
			}
			amount := new(big.Int).Mul(ent.Total, shareBps)
			amount.Div(amount, big.NewInt(evm.BPS))
			if amount.IsInt64() {
				claim.AmountRao = amount.Int64()
			}
			switch {
			case claimed[epoch]:
				claim.Status = SnClaimStatusClaimed
			case block > ent.ExpiryBlock:
				claim.Status = SnClaimStatusExpired
			default:
				claim.Status = SnClaimStatusClaimable
				plans[epoch] = &snClaimPlan{
					epoch:    epoch,
					shareBps: shareBps,
					proof:    leaf.Proof,
					amount:   amount,
					claim:    claim,
				}
			}
			claims = append(claims, claim)
		case evm.StatusFunded:
			claim.Status = SnClaimStatusOpen
			claims = append(claims, claim)
		case evm.StatusUnset:
			if epoch < currentEpoch-1 && txHash == "" {
				continue
			}
			claim.Status = SnClaimStatusOpen
			claims = append(claims, claim)
		case evm.StatusRootMissed:
			if !recent && txHash == "" {
				continue
			}
			claim.Status = SnClaimStatusNotFinalized
			claim.Message = "payout root missed"
			claims = append(claims, claim)
		case evm.StatusCarried:
			if !recent && txHash == "" {
				continue
			}
			claim.Status = SnClaimStatusExpired
			claim.Message = "unclaimed funds carried forward"
			claims = append(claims, claim)
		default:
			continue
		}
	}
	return claims, plans, nil
}

func (self *snClaimEngine) chainHead(ctx context.Context) (uint64, int64, error) {
	block, err := self.client.BlockNumber(ctx)
	if err != nil {
		return 0, 0, err
	}
	currentEpoch, err := self.currentEpoch(ctx)
	if err != nil {
		return 0, 0, err
	}
	return block, currentEpoch, nil
}

// Lays the policy's windows on the epoch's start block, as
// STCoordinator.epochEndBlock and finalizeOperatorEpoch do, and dates the
// heights from the head block.
func snEpochScheduleAt(epoch int64, startBlock uint64, policy *evm.Policy, headBlock uint64, headMillis int64) *SnEpochSchedule {
	end := startBlock + policy.EpochBlocks
	claimOpen := end + policy.FinalizeOffsetBlocks
	// the block before the start of epoch + TTL + grace + 1
	expiry := end + (policy.ClaimTtlEpochs+policy.ClaimGraceEpochs)*policy.EpochBlocks - 1
	millis := func(block uint64) int64 {
		return headMillis + (int64(block)-int64(headBlock))*snBlockSeconds*1000
	}
	return &SnEpochSchedule{
		Epoch:                 epoch,
		EpochBlocks:           int64(policy.EpochBlocks),
		ClaimOpenOffsetBlocks: int64(policy.FinalizeOffsetBlocks),
		ClaimTtlEpochs:        int64(policy.ClaimTtlEpochs),
		ClaimGraceEpochs:      int64(policy.ClaimGraceEpochs),
		EndBlock:              int64(end),
		ClaimOpenBlock:        int64(claimOpen),
		ExpiryBlock:           int64(expiry),
		HeadBlock:             int64(headBlock),
		HeadMillis:            headMillis,
		EndMillis:             millis(end),
		ClaimOpenMillis:       millis(claimOpen),
		ExpiryMillis:          millis(expiry),
	}
}

// Reads the epoch's start block and policy from the coordinator, and the
// head block's time.
func (self *snClaimEngine) schedule(ctx context.Context, epoch int64) (*SnEpochSchedule, error) {
	startData, err := evm.PackEpochStartBlock(big.NewInt(epoch))
	if err != nil {
		return nil, err
	}
	policyData, err := evm.PackPolicyAt(big.NewInt(epoch))
	if err != nil {
		return nil, err
	}
	rets, errs, err := self.client.EthCallBatch(ctx, self.coordinator, [][]byte{startData, policyData})
	if err != nil {
		return nil, err
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	start, err := evm.DecodeUint(rets[0])
	if err != nil {
		return nil, err
	}
	if !start.IsUint64() {
		return nil, errors.New("epoch start block overflows uint64")
	}
	policy, err := evm.DecodePolicy(rets[1])
	if err != nil {
		return nil, err
	}
	headBlock, headTime, err := self.client.LatestHeader(ctx)
	if err != nil {
		return nil, err
	}
	return snEpochScheduleAt(epoch, start.Uint64(), policy, headBlock, int64(headTime)*1000), nil
}

// claims scans from max(fromEpoch, current - lookback) to the current epoch,
// and only up to the epoch before the pool's first v2 epoch (firstV2Epoch).
func (self *snClaimEngine) claims(ctx context.Context, fromEpoch int64) *SnClaimsResult {
	result := &SnClaimsResult{Claims: NewSnEpochClaimList(), ColdkeySs58: self.coldkeySs58}
	block, currentEpoch, err := self.chainHead(ctx)
	if err != nil {
		result.Error = snErrorFromErr(err)
		return result
	}
	result.BlockNumber = int64(block)
	result.CurrentEpoch = currentEpoch
	// best effort: the claims stand without it
	if schedule, err := self.schedule(ctx, currentEpoch); err == nil {
		result.Schedule = schedule
	}
	start := max(currentEpoch-self.settings.lookback(), 0)
	if fromEpoch > start {
		start = fromEpoch
	}
	end := currentEpoch
	if firstV2Epoch, ok := self.firstV2Epoch(ctx); ok {
		end = min(end, firstV2Epoch-1)
	}
	epochs := make([]int64, 0, max(end-start+1, 0))
	for epoch := start; epoch <= end; epoch++ {
		epochs = append(epochs, epoch)
	}
	claims, plans, err := self.views(ctx, epochs, block, currentEpoch)
	if err != nil {
		result.Error = snErrorFromErr(err)
		return result
	}
	// newest first
	for i := len(claims) - 1; i >= 0; i-- {
		result.Claims.Add(claims[i])
	}
	var total int64
	for _, plan := range plans {
		if plan.amount.IsInt64() {
			total += plan.amount.Int64()
		}
	}
	result.TotalClaimableRao = total
	return result
}

func (self *snClaimEngine) calldata(plan *snClaimPlan) ([]byte, error) {
	return evm.PackClaim(big.NewInt(plan.epoch), self.noId, self.coldkey, plan.shareBps, plan.proof)
}

// plan resolves a single epoch; a nil plan comes with the reason. An epoch
// from the pool's first v2 epoch on is not read: v2 settles it.
func (self *snClaimEngine) plan(ctx context.Context, epoch int64) (*snClaimPlan, string, error) {
	block, currentEpoch, err := self.chainHead(ctx)
	if err != nil {
		return nil, "", err
	}
	if firstV2Epoch, ok := self.firstV2Epoch(ctx); ok && firstV2Epoch <= epoch {
		return nil, fmt.Sprintf("%s: settlement v2 settles epoch %d, from epoch %d; its share is in the v2 account", SnErrorCodeNotClaimable, epoch, firstV2Epoch), nil
	}
	claims, plans, err := self.views(ctx, []int64{epoch}, block, currentEpoch)
	if err != nil {
		return nil, "", err
	}
	if plan := plans[epoch]; plan != nil {
		return plan, "", nil
	}
	for _, claim := range claims {
		switch claim.Status {
		case SnClaimStatusClaimed:
			return nil, SnErrorCodeAlreadyClaimed + ": epoch already claimed", nil
		case SnClaimStatusExpired:
			return nil, SnErrorCodeExpired + ": the claim window for this epoch has closed", nil
		default:
			reason := claim.Status
			if claim.Message != "" {
				reason = claim.Message
			}
			return nil, SnErrorCodeNotClaimable + ": " + reason, nil
		}
	}
	return nil, SnErrorCodeNotClaimable + ": no entitlement for this coldkey in this epoch", nil
}

func (self *snClaimEngine) unsignedTxs(ctx context.Context, epochs []int64) (*SnUnsignedTxList, error) {
	list := NewSnUnsignedTxList()
	var firstReason string
	for _, epoch := range epochs {
		plan, reason, err := self.plan(ctx, epoch)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			if firstReason == "" {
				firstReason = fmt.Sprintf("epoch %d: %s", epoch, reason)
			}
			continue
		}
		data, err := self.calldata(plan)
		if err != nil {
			return nil, err
		}
		tx := &SnUnsignedTx{
			Epoch:   epoch,
			ChainId: self.settings.ChainId,
			To:      evm.AddressHex(self.vault),
			Data:    "0x" + hex.EncodeToString(data),
			Value:   "0",
			Gas:     int64(snClaimGasFloor),
		}
		if plan.amount.IsInt64() {
			tx.AmountRao = plan.amount.Int64()
		}
		list.Add(tx)
	}
	if list.Len() == 0 {
		if firstReason == "" {
			firstReason = "no epochs"
		}
		return nil, errors.New(firstReason)
	}
	return list, nil
}

func snFailMessage(err error) string {
	var rpcErr *evm.RpcError
	switch {
	case errors.Is(err, evm.ErrUnreachable):
		return SnErrorCodeChainRpcUnreachable + ": " + err.Error()
	case errors.As(err, &rpcErr):
		reason := rpcErr.Reason()
		lower := strings.ToLower(reason)
		switch {
		case strings.Contains(lower, "insufficient funds") || strings.Contains(lower, "balance too low"):
			return SnErrorCodeNeedsGas + ": " + reason
		case reason == "AlreadyClaimed":
			return SnErrorCodeAlreadyClaimed + ": " + reason
		case reason == "ClaimExpired":
			return SnErrorCodeExpired + ": " + reason
		case reason == "InvalidProof":
			return SnErrorCodeProofMismatch + ": " + reason
		default:
			return SnErrorCodeClaimFailed + ": " + reason
		}
	default:
		return SnErrorCodeClaimFailed + ": " + err.Error()
	}
}

func snFormatTao(wei *big.Int) string {
	tao, _ := new(big.Float).Quo(new(big.Float).SetInt(wei), snWeiPerTao).Float64()
	return fmt.Sprintf("%.6f TAO", tao)
}

func snNeedsGasMessage(maxCost *big.Int, balance *big.Int, gasKey *SnGasKey) string {
	return fmt.Sprintf("%s: this claim needs up to %s of gas, the gas key %s has %s; send TAO to %s", SnErrorCodeNeedsGas, snFormatTao(maxCost), gasKey.Address, snFormatTao(balance), gasKey.MirrorSs58)
}

// snClaimGasFloor is the least gas limit a v1 claim is signed with: the most
// a claim needed before runtime 478 for its payment, with about 6% to spare
// (VERSION2-LAUNCH.md §2.6). The vault pays a claim only if the runtime
// admits its stake transfer, and below that it accepts the claim and defers
// the payment (ClaimPaymentDeferred), so eth_estimateGas, which finds the
// least gas that succeeds, sizes the deferral. Measured on nodes built from
// runtimes 475 and 477 (sn scripts/runtime-rehearsal), with sn 9918b71c's
// STSettlementVault and a depth-11 proof, beyond a v1 root's 2,000 accounts:
// a claim was estimated at 515,668 to 563,837 gas and deferred at that plus a
// quarter, and needed up to 2,512,208 gas to pay for a later claim of an
// epoch, 2,529,254 for an epoch's first and 2,546,625 for the vault's first.
// Runtime 478 admits the transfer against the vault's own StakingHotkeys list,
// 8,750 gas an entry, which third parties can lengthen between an estimate
// and the claim's inclusion.
const snClaimGasFloor uint64 = 2_700_000

// snSignClaim signs a claim of data to `to` with the gas limit gas, from the
// gas key, at the chain's current price: EIP-1559 at twice the base fee plus
// the tip when txType asks for it and the chain has a base fee, else legacy
// at 1.1 × eth_gasPrice. It returns the raw transaction and the most it can
// cost, the gas limit × the price. It is signed with the nonce of the gas key's
// turn on the chain (snGasKeyTurn.nonce), which the transaction is sent within.
func snSignClaim(ctx context.Context, client *evm.Client, chainId *big.Int, txType string, turn *snGasKeyTurn, key *secp.PrivateKey, to [20]byte, data []byte, gas uint64) ([]byte, *big.Int, error) {
	if turn.id != (snGasKeyId{chainId: chainId.Int64(), address: evm.AddressOf(key)}) {
		return nil, nil, errors.New("the turn is another key's or another chain's")
	}
	var baseFee *big.Int
	if txType == SnTxTypeEip1559 {
		if fee, err := client.LatestBaseFee(ctx); err == nil && fee != nil && fee.Sign() > 0 {
			baseFee = fee
		}
	}
	nonce, err := turn.nonce(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	if baseFee != nil {
		tip, err := client.MaxPriorityFeePerGas(ctx)
		if err != nil || tip == nil {
			tip = big.NewInt(1_000_000_000)
		}
		feeCap := new(big.Int).Mul(baseFee, big.NewInt(2))
		feeCap.Add(feeCap, tip)
		tx := &evm.DynamicFeeTx{Nonce: nonce, MaxPriorityFeePerGas: tip, MaxFeePerGas: feeCap, Gas: gas, To: to, Value: big.NewInt(0), Data: data}
		raw, _, err := tx.Signed(chainId, key)
		return raw, new(big.Int).Mul(feeCap, new(big.Int).SetUint64(gas)), err
	}
	gasPrice, err := client.GasPrice(ctx)
	if err != nil {
		return nil, nil, err
	}
	gasPrice = new(big.Int).Div(new(big.Int).Mul(gasPrice, big.NewInt(11)), big.NewInt(10))
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(1)
	}
	tx := &evm.LegacyTx{Nonce: nonce, GasPrice: gasPrice, Gas: gas, To: to, Value: big.NewInt(0), Data: data}
	raw, _, err := tx.Signed(chainId, key)
	return raw, new(big.Int).Mul(gasPrice, new(big.Int).SetUint64(gas)), err
}

// snSendClaim signs a claim (snSignClaim) and broadcasts it unless balance
// cannot pay for it, within the gas key's turn (snGasKeyTurn): from the nonce
// read until a node has answered the broadcast, and not while the caller waits
// for the receipt. It returns the transaction's hash, or the message the claim
// fails with and nothing sent: needs_gas when balance is less than the gas
// limit × the price.
func snSendClaim(ctx context.Context, client *evm.Client, chainId *big.Int, txType string, key *secp.PrivateKey, to [20]byte, data []byte, gas uint64, balance *big.Int) (txHash string, failure string) {
	turn, err := snTakeGasKeyTurn(ctx, chainId, key)
	if err != nil {
		return "", snFailMessage(err)
	}
	defer turn.release()
	raw, maxCost, err := snSignClaim(ctx, client, chainId, txType, turn, key, to, data, gas)
	if err != nil {
		return "", snFailMessage(err)
	}
	if balance.Cmp(maxCost) < 0 {
		return "", snNeedsGasMessage(maxCost, balance, snGasKeyInfo(key))
	}
	txHash, err = client.SendRawTransaction(ctx, raw)
	if err != nil {
		return "", snFailMessage(err)
	}
	turn.sent()
	return txHash, ""
}

// send claims one epoch with the gas key and reports through the callback.
func (self *snClaimEngine) send(ctx context.Context, key *secp.PrivateKey, epoch int64, callback SnClaimCallback) {
	plan, reason, err := self.plan(ctx, epoch)
	if err != nil {
		callback.Failed(epoch, snFailMessage(err))
		return
	}
	if plan == nil {
		callback.Failed(epoch, reason)
		return
	}
	data, err := self.calldata(plan)
	if err != nil {
		callback.Failed(epoch, SnErrorCodeClaimFailed+": "+err.Error())
		return
	}
	from := evm.AddressOf(key)
	gasKey := snGasKeyInfo(key)
	balance, err := self.client.Balance(ctx, from)
	if err != nil {
		callback.Failed(epoch, snFailMessage(err))
		return
	}
	if balance.Sign() == 0 {
		callback.Failed(epoch, fmt.Sprintf("%s: the gas key %s has no TAO; send a little TAO to %s", SnErrorCodeNeedsGas, gasKey.Address, gasKey.MirrorSs58))
		return
	}
	gas, err := self.client.EstimateGas(ctx, from, self.vault, data, nil)
	if err != nil {
		callback.Failed(epoch, snFailMessage(err))
		return
	}
	// the estimate plus a quarter, and never less than a claim needs to pay
	gas = max(gas+gas/4, snClaimGasFloor)
	txHash, failure := snSendClaim(ctx, self.client, self.chainId, self.settings.TxType, key, self.vault, data, gas, balance)
	if failure != "" {
		callback.Failed(epoch, failure)
		return
	}
	self.txHashes[epoch] = txHash
	if self.onSent != nil {
		self.onSent(epoch, txHash)
	}
	callback.Sent(epoch, txHash)
	receipt, err := self.client.WaitReceipt(ctx, txHash, snClaimReceiptPoll, snClaimReceiptTimeout)
	if err != nil {
		callback.Failed(epoch, SnErrorCodeClaimFailed+": "+err.Error())
		return
	}
	if !receipt.Status {
		callback.Failed(epoch, SnErrorCodeClaimFailed+": the claim transaction reverted")
		return
	}
	amountRao := int64(0)
	if plan.amount.IsInt64() {
		amountRao = plan.amount.Int64()
	}
	callback.Confirmed(epoch, txHash, amountRao)
}

// device

func (self *snDevice) snClaimEngine() (*snClaimEngine, *SnError) {
	wallet := self.GetSnWallet()
	if wallet == nil {
		return nil, newSnError(SnErrorCodeConnectWalletFirst, "connect a Bittensor wallet first")
	}
	settings := self.GetSnChainSettings()
	artifactBaseUrl := self.snArtifactBaseUrl(settings)
	localState := self.snLocalState()
	var txHashes map[int64]string
	if localState != nil {
		txHashes = localState.getSnClaimTxHashes()
	}
	api := self.api()
	fetch := func(ctx context.Context, url string) ([]byte, error) {
		return api.getHttpGetRaw()(ctx, url, "")
	}
	store := &snLocalArtifactStore{localState: localState, memory: self.state.artifacts}
	engine, snErr := newSnClaimEngine(settings, wallet.ColdkeySs58, artifactBaseUrl, fetch, store, txHashes)
	if snErr != nil {
		return nil, snErr
	}
	engine.onSent = func(epoch int64, txHash string) {
		if localState != nil {
			_ = localState.setSnClaimTxHash(epoch, txHash)
		}
	}
	return engine, nil
}

// snArtifactBaseUrl is where this device reads what the operator publishes:
// the configured artifact host, else the network space api ("" for the
// default host).
func (self *snDevice) snArtifactBaseUrl(settings *SnChainSettings) string {
	if settings.ArtifactBaseUrl == "" && self.networkSpace != nil {
		return self.networkSpace.GetApiUrl()
	}
	return settings.ArtifactBaseUrl
}

func (self *snDevice) snWalletFromEpoch() int64 {
	if wallet := self.GetSnWallet(); wallet != nil {
		return wallet.FromEpoch
	}
	return 0
}

// SnClaims reads the connected coldkey's entitlements from the vault.
func (self *snDevice) SnClaims(callback SnClaimsCallback) {
	go connect.HandleError(func() {
		var result *SnClaimsResult
		engine, snErr := self.snClaimEngine()
		if snErr != nil {
			result = &SnClaimsResult{Claims: NewSnEpochClaimList(), Error: snErr}
		} else {
			ctx, cancel := context.WithTimeout(self.ctx, snClaimsTimeout)
			defer cancel()
			result = engine.claims(ctx, self.snWalletFromEpoch())
		}
		if callback != nil {
			callback.Result(result, nil)
		}
	})
}

// SnClaim sends claim transactions for the epochs, one after another,
// signed with the device gas key. Claims from the same gas key take turns
// to sign and send (snGasKeyTurn), so one started beside an SnLedgerClaim, or
// beside another SnClaim, sends with the next nonce.
func (self *snDevice) SnClaim(epochs *Int64List, callback SnClaimCallback) {
	go connect.HandleError(func() {
		defer callback.Done()
		var requested []int64
		if epochs != nil {
			requested = append(requested, epochs.values...)
		}
		engine, snErr := self.snClaimEngine()
		if snErr != nil {
			for _, epoch := range requested {
				callback.Failed(epoch, snErr.Code+": "+snErr.Message)
			}
			return
		}
		key, err := self.snGasPrivateKey()
		if err != nil {
			for _, epoch := range requested {
				callback.Failed(epoch, SnErrorCodeLocalState+": "+err.Error())
			}
			return
		}
		for _, epoch := range requested {
			ctx, cancel := context.WithTimeout(self.ctx, snClaimTimeout)
			engine.send(ctx, key, epoch, callback)
			cancel()
		}
	})
}

// SnClaimTransactions builds unsigned claim transactions for an external
// signer.
func (self *snDevice) SnClaimTransactions(epochs *Int64List) (*SnUnsignedTxList, error) {
	engine, snErr := self.snClaimEngine()
	if snErr != nil {
		return nil, errors.New(snErr.Code + ": " + snErr.Message)
	}
	ctx, cancel := context.WithTimeout(self.ctx, snClaimsTimeout)
	defer cancel()
	var requested []int64
	if epochs != nil {
		requested = append(requested, epochs.values...)
	}
	return engine.unsignedTxs(ctx, requested)
}

// hosts without a DeviceLocal (web)

// SnClaimsFor reads a coldkey's entitlements with explicit settings.
// fromEpoch = 0 scans the full lookback window.
func SnClaimsFor(settings *SnChainSettings, coldkeySs58 string, fromEpoch int64, callback SnClaimsCallback) {
	go connect.HandleError(func() {
		var result *SnClaimsResult
		engine, snErr := newSnClaimEngine(settings, coldkeySs58, "", nil, nil, nil)
		if snErr != nil {
			result = &SnClaimsResult{Claims: NewSnEpochClaimList(), Error: snErr}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), snClaimsTimeout)
			defer cancel()
			result = engine.claims(ctx, fromEpoch)
		}
		if callback != nil {
			callback.Result(result, nil)
		}
	})
}

// SnClaimTransactionsFor builds unsigned claim transactions with explicit
// settings, for an injected browser wallet.
func SnClaimTransactionsFor(settings *SnChainSettings, coldkeySs58 string, epochs *Int64List) (*SnUnsignedTxList, error) {
	engine, snErr := newSnClaimEngine(settings, coldkeySs58, "", nil, nil, nil)
	if snErr != nil {
		return nil, errors.New(snErr.Code + ": " + snErr.Message)
	}
	ctx, cancel := context.WithTimeout(context.Background(), snClaimsTimeout)
	defer cancel()
	var requested []int64
	if epochs != nil {
		requested = append(requested, epochs.values...)
	}
	return engine.unsignedTxs(ctx, requested)
}
