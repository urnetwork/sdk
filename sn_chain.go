//go:build !sidecar_page

package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk/sn/evm"
)

// Subtensor EVM chain ids.
const (
	SnChainIdMainnet int64 = 964
	SnChainIdTestnet int64 = 945
)

// Transaction types the claim path can sign.
const (
	SnTxTypeLegacy  = "legacy"
	SnTxTypeEip1559 = "eip1559"
)

const (
	snDefaultLookbackEpochs int64 = 128
	snRpcTimeout                  = 30 * time.Second
)

// SnChainSettings are the release constants for settling UR protocol
// entitlements: the chain, the vault and coordinator contracts, URnetwork's
// network-operator id and where payout artifacts are published. Defaults
// are compiled in; the network space values and the device's local
// settings override them (see DeviceLocal.GetSnChainSettings).
type SnChainSettings struct {
	ChainId      int64  `json:"chain_id"`
	VaultAddress string `json:"vault_address"`
	// the settlement v2 vault (STSettlementVault2), lowercase 0x; v2 claims
	// go only to this address. "" = v2 claims are not configured
	Vault2Address string `json:"vault2_address"`
	// the claim batcher (STClaimBatcher) that claims two or more v2 accounts
	// in one transaction, lowercase 0x; used only when its code is the
	// release batcher's. "" = every account is claimed alone
	ClaimBatcherAddress string `json:"claim_batcher_address"`
	CoordinatorAddress  string `json:"coordinator_address"`
	// URnetwork's network-operator id in the coordinator (decimal or 0x hex)
	NoId   string `json:"no_id"`
	Netuid int64  `json:"netuid"`
	// "https://…/tx/%s"
	ExplorerTxUrl string `json:"explorer_tx_url"`
	// where "/sn/artifact?hash=…" and the v2 "/sn/ledger/account" are
	// served; "" = the network space api url
	ArtifactBaseUrl string `json:"artifact_base_url"`
	// SnTxTypeLegacy (default) or SnTxTypeEip1559
	TxType string `json:"tx_type"`
	// how many epochs back SnClaims scans (default 128)
	LookbackEpochs int64 `json:"lookback_epochs"`

	rpcUrls []string
}

type snChainSettingsJson struct {
	ChainId             int64    `json:"chain_id"`
	VaultAddress        string   `json:"vault_address"`
	Vault2Address       string   `json:"vault2_address"`
	ClaimBatcherAddress string   `json:"claim_batcher_address"`
	CoordinatorAddress  string   `json:"coordinator_address"`
	NoId                string   `json:"no_id"`
	Netuid              int64    `json:"netuid"`
	ExplorerTxUrl       string   `json:"explorer_tx_url"`
	ArtifactBaseUrl     string   `json:"artifact_base_url"`
	TxType              string   `json:"tx_type"`
	LookbackEpochs      int64    `json:"lookback_epochs"`
	RpcUrls             []string `json:"rpc_urls"`
}

func NewSnChainSettings() *SnChainSettings {
	return &SnChainSettings{}
}

// DefaultSnChainSettings returns the mainnet release constants. The contract
// addresses and operator id are filled by the network space values, the
// server's /sn/epoch (DeviceLocal.SyncSnChainSettings) or the device
// settings; the chain, rpc and explorer are compiled in.
//
// Vault2Address pins the deployed mainnet STSettlementVault2. The server's
// /sn/epoch never sets it: a claim target comes from the release or the
// network space's explicit sn_chain settings. Claims remain unavailable until
// an account has finalized, claimable v2 funds.
//
// ClaimBatcherAddress pins the deployed mainnet STClaimBatcher, whose code is
// the release batcher's (keccak 0x2964c288…2c26).
func DefaultSnChainSettings() *SnChainSettings {
	return &SnChainSettings{
		Vault2Address:       "0xe4865eb1bebdf5c6a10c9d37f3ccdd59aee8f20c",
		ClaimBatcherAddress: snMainnetClaimBatcher,
		ChainId:             SnChainIdMainnet,
		Netuid:              25,
		ExplorerTxUrl:       "https://evm.taostats.io/tx/%s",
		TxType:              SnTxTypeLegacy,
		LookbackEpochs:      snDefaultLookbackEpochs,
		rpcUrls:             []string{"https://lite.chain.opentensor.ai"},
	}
}

// SnTestnetChainSettings returns the Bittensor testnet constants.
func SnTestnetChainSettings() *SnChainSettings {
	return &SnChainSettings{
		ChainId:        SnChainIdTestnet,
		Netuid:         25,
		ExplorerTxUrl:  "https://evm-testnet.taostats.io/tx/%s",
		TxType:         SnTxTypeLegacy,
		LookbackEpochs: snDefaultLookbackEpochs,
		rpcUrls:        []string{"https://test.chain.opentensor.ai"},
	}
}

func (self *SnChainSettings) RpcUrls() *StringList {
	list := NewStringList()
	list.addAll(self.rpcUrls...)
	return list
}

func (self *SnChainSettings) SetRpcUrls(urls *StringList) {
	self.rpcUrls = nil
	if urls != nil {
		self.rpcUrls = append([]string(nil), urls.values...)
	}
}

func (self *SnChainSettings) AddRpcUrl(url string) {
	url = strings.TrimSpace(url)
	if url != "" {
		self.rpcUrls = append(self.rpcUrls, url)
	}
}

func (self *SnChainSettings) ClearRpcUrls() {
	self.rpcUrls = nil
}

func (self *SnChainSettings) Copy() *SnChainSettings {
	if self == nil {
		return nil
	}
	c := *self
	c.rpcUrls = append([]string(nil), self.rpcUrls...)
	return &c
}

// Merge overlays the non-empty fields of overrides on a copy of self.
func (self *SnChainSettings) Merge(overrides *SnChainSettings) *SnChainSettings {
	merged := self.Copy()
	if merged == nil {
		merged = &SnChainSettings{}
	}
	if overrides == nil {
		return merged
	}
	if overrides.ChainId != 0 {
		merged.ChainId = overrides.ChainId
	}
	if overrides.VaultAddress != "" {
		merged.VaultAddress = overrides.VaultAddress
	}
	if overrides.Vault2Address != "" {
		merged.Vault2Address = overrides.Vault2Address
	}
	if overrides.ClaimBatcherAddress != "" {
		merged.ClaimBatcherAddress = overrides.ClaimBatcherAddress
	}
	if overrides.CoordinatorAddress != "" {
		merged.CoordinatorAddress = overrides.CoordinatorAddress
	}
	if overrides.NoId != "" {
		merged.NoId = overrides.NoId
	}
	if overrides.Netuid != 0 {
		merged.Netuid = overrides.Netuid
	}
	if overrides.ExplorerTxUrl != "" {
		merged.ExplorerTxUrl = overrides.ExplorerTxUrl
	}
	if overrides.ArtifactBaseUrl != "" {
		merged.ArtifactBaseUrl = overrides.ArtifactBaseUrl
	}
	if overrides.TxType != "" {
		merged.TxType = overrides.TxType
	}
	if overrides.LookbackEpochs != 0 {
		merged.LookbackEpochs = overrides.LookbackEpochs
	}
	if len(overrides.rpcUrls) > 0 {
		merged.rpcUrls = append([]string(nil), overrides.rpcUrls...)
	}
	return merged
}

// IsConfigured reports whether claims can be read: rpc, vault, coordinator
// and operator id are all set.
func (self *SnChainSettings) IsConfigured() bool {
	return self != nil && self.validate() == nil
}

func (self *SnChainSettings) validate() error {
	if self == nil {
		return errors.New("nil chain settings")
	}
	if len(self.rpcUrls) == 0 {
		return errors.New("no rpc urls")
	}
	if self.ChainId <= 0 {
		return errors.New("chain id not set")
	}
	if _, err := self.vault(); err != nil {
		return fmt.Errorf("vault address: %w", err)
	}
	if _, err := self.coordinator(); err != nil {
		return fmt.Errorf("coordinator address: %w", err)
	}
	if _, err := self.noId(); err != nil {
		return fmt.Errorf("no id: %w", err)
	}
	return nil
}

// ExplorerUrlForTx renders the explorer link for a transaction hash.
func (self *SnChainSettings) ExplorerUrlForTx(txHash string) string {
	if self == nil || self.ExplorerTxUrl == "" || txHash == "" {
		return ""
	}
	if strings.Contains(self.ExplorerTxUrl, "%s") {
		return fmt.Sprintf(self.ExplorerTxUrl, txHash)
	}
	return strings.TrimSuffix(self.ExplorerTxUrl, "/") + "/" + txHash
}

func (self *SnChainSettings) MarshalJSON() ([]byte, error) {
	return json.Marshal(&snChainSettingsJson{
		ChainId:             self.ChainId,
		VaultAddress:        self.VaultAddress,
		Vault2Address:       self.Vault2Address,
		ClaimBatcherAddress: self.ClaimBatcherAddress,
		CoordinatorAddress:  self.CoordinatorAddress,
		NoId:                self.NoId,
		Netuid:              self.Netuid,
		ExplorerTxUrl:       self.ExplorerTxUrl,
		ArtifactBaseUrl:     self.ArtifactBaseUrl,
		TxType:              self.TxType,
		LookbackEpochs:      self.LookbackEpochs,
		RpcUrls:             self.rpcUrls,
	})
}

func (self *SnChainSettings) UnmarshalJSON(b []byte) error {
	var j snChainSettingsJson
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*self = SnChainSettings{
		ChainId:             j.ChainId,
		VaultAddress:        j.VaultAddress,
		Vault2Address:       j.Vault2Address,
		ClaimBatcherAddress: j.ClaimBatcherAddress,
		CoordinatorAddress:  j.CoordinatorAddress,
		NoId:                j.NoId,
		Netuid:              j.Netuid,
		ExplorerTxUrl:       j.ExplorerTxUrl,
		ArtifactBaseUrl:     j.ArtifactBaseUrl,
		TxType:              j.TxType,
		LookbackEpochs:      j.LookbackEpochs,
		rpcUrls:             j.RpcUrls,
	}
	return nil
}

func (self *SnChainSettings) vault() ([20]byte, error) {
	return evm.ParseAddress(self.VaultAddress)
}

// vault2 parses Vault2Address, which must be set and nonzero.
func (self *SnChainSettings) vault2() ([20]byte, error) {
	if self.Vault2Address == "" {
		return [20]byte{}, errors.New("not set")
	}
	address, err := evm.ParseAddress(self.Vault2Address)
	if err == nil && address == ([20]byte{}) {
		err = errors.New("the zero address")
	}
	return address, err
}

// The mainnet claim batcher (sn VERSION2-FINAL.md §10.2), the address the
// server's claim relay batches through.
const snMainnetClaimBatcher = "0x14174e7c5671ce1499aef9c68d74bebffa58c41a"

// claimBatcher parses ClaimBatcherAddress; false when none is set.
func (self *SnChainSettings) claimBatcher() ([20]byte, bool, error) {
	if self.ClaimBatcherAddress == "" {
		return [20]byte{}, false, nil
	}
	address, err := evm.ParseAddress(self.ClaimBatcherAddress)
	if err == nil && address == ([20]byte{}) {
		err = errors.New("the zero address")
	}
	return address, err == nil, err
}

func (self *SnChainSettings) coordinator() ([20]byte, error) {
	return evm.ParseAddress(self.CoordinatorAddress)
}

func (self *SnChainSettings) noId() (*big.Int, error) {
	v, err := evm.ParseUint256(self.NoId)
	if err != nil {
		return nil, err
	}
	if v.Sign() == 0 {
		return nil, errors.New("no id is zero")
	}
	return v, nil
}

func (self *SnChainSettings) chainClient() *evm.Client {
	return evm.NewClient(self.rpcUrls, snRpcTimeout)
}

func (self *SnChainSettings) lookback() int64 {
	if self.LookbackEpochs > 0 {
		return self.LookbackEpochs
	}
	return snDefaultLookbackEpochs
}

// GetSnChainSettings returns the effective settings: compiled defaults,
// overlaid by the network space values, overlaid by the device settings
// stored with SetSnChainSettings.
func (self *snDevice) GetSnChainSettings() *SnChainSettings {
	settings := DefaultSnChainSettings()
	if self.networkSpace != nil {
		if values := self.networkSpace.values; values.SnChain != nil {
			settings = settings.Merge(values.SnChain)
		}
	}
	if localState := self.snLocalState(); localState != nil {
		settings = settings.Merge(localState.GetSnChainSettings())
	}
	return settings
}

// SetSnChainSettings stores device overrides (nil clears them).
func (self *snDevice) SetSnChainSettings(settings *SnChainSettings) error {
	localState := self.snLocalState()
	if localState == nil {
		return errors.New(SnErrorCodeLocalState)
	}
	return localState.SetSnChainSettings(settings)
}

// SyncSnChainSettings fills the contract addresses and operator id from the
// server's /sn/epoch when they are not configured yet. This is release
// configuration discovery only; claims themselves never go through the api.
func (self *snDevice) SyncSnChainSettings(callback SnEpochCallback) {
	go connect.HandleError(func() {
		result, err := self.api().SnEpochSyncWithContext(self.ctx)
		if err == nil && result != nil {
			overrides := &SnChainSettings{
				ChainId:            result.ChainId,
				CoordinatorAddress: result.ContractAddress,
				VaultAddress:       result.SettlementVaultAddress,
				Netuid:             result.Netuid,
			}
			if result.NoId != 0 {
				overrides.NoId = fmt.Sprintf("%d", result.NoId)
			}
			if result.RpcUrl != "" {
				overrides.AddRpcUrl(result.RpcUrl)
			}
			if localState := self.snLocalState(); localState != nil {
				merged := localState.GetSnChainSettings().Merge(overrides)
				// best effort: the merged settings are also returned through GetSnChainSettings
				_ = localState.SetSnChainSettings(merged)
			}
		}
		if callback != nil {
			callback.Result(result, err)
		}
	})
}
