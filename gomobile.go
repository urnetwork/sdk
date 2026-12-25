//go:build !sidecar_page

package sdk

import (
	"encoding/json"
	"slices"
)

type Float32List struct {
	exportedList[float32]
}

func NewFloat32List() *Float32List {
	return &Float32List{
		exportedList: *newExportedList[float32](),
	}
}

func (self *Float32List) Contains(v float32) bool {
	return slices.Contains(self.values, v)
}

type Float64List struct {
	exportedList[float64]
}

func NewFloat64List() *Float64List {
	return &Float64List{
		exportedList: *newExportedList[float64](),
	}
}

func (self *Float64List) Contains(v float64) bool {
	return slices.Contains(self.values, v)
}

type BoolList struct {
	exportedList[bool]
}

func NewBoolList() *BoolList {
	return &BoolList{
		exportedList: *newExportedList[bool](),
	}
}

func (self *BoolList) Contains(v bool) bool {
	return slices.Contains(self.values, v)
}

type TransferPathList struct {
	exportedList[*TransferPath]
}

func NewTransferPathList() *TransferPathList {
	return &TransferPathList{
		exportedList: *newExportedList[*TransferPath](),
	}
}

type ProviderSpecList struct {
	exportedList[*ProviderSpec]
}

func NewProviderSpecList() *ProviderSpecList {
	return &ProviderSpecList{
		exportedList: *newExportedList[*ProviderSpec](),
	}
}

type FindProvidersProviderList struct {
	exportedList[*FindProvidersProvider]
}

func NewFindProvidersProviderList() *FindProvidersProviderList {
	return &FindProvidersProviderList{
		exportedList: *newExportedList[*FindProvidersProvider](),
	}
}

type ProviderGridPointList struct {
	exportedList[*ProviderGridPoint]
}

func NewProviderGridPointList() *ProviderGridPointList {
	return &ProviderGridPointList{
		exportedList: *newExportedList[*ProviderGridPoint](),
	}
}

type LocationResultList struct {
	exportedList[*LocationResult]
}

func NewLocationResultList() *LocationResultList {
	return &LocationResultList{
		exportedList: *newExportedList[*LocationResult](),
	}
}

type LocationGroupResultList struct {
	exportedList[*LocationGroupResult]
}

func NewLocationGroupResultList() *LocationGroupResultList {
	return &LocationGroupResultList{
		exportedList: *newExportedList[*LocationGroupResult](),
	}
}

type LocationDeviceResultList struct {
	exportedList[*LocationDeviceResult]
}

func NewLocationDeviceResultList() *LocationDeviceResultList {
	return &LocationDeviceResultList{
		exportedList: *newExportedList[*LocationDeviceResult](),
	}
}

type ConnectLocationList struct {
	exportedList[*ConnectLocation]
}

func NewConnectLocationList() *ConnectLocationList {
	return &ConnectLocationList{
		exportedList: *newExportedList[*ConnectLocation](),
	}
}

type AccountWalletsList struct {
	exportedList[*AccountWallet]
}

func NewAccountWalletsList() *AccountWalletsList {
	return &AccountWalletsList{
		exportedList: *newExportedList[*AccountWallet](),
	}
}

type AccountPaymentsList struct {
	exportedList[*AccountPayment]
}

func NewAccountPaymentsList() *AccountPaymentsList {
	return &AccountPaymentsList{
		exportedList: *newExportedList[*AccountPayment](),
	}
}

// An email or phone password sign-in of the account, one entry of the
// server's `user_auths` (GET /network/user).
type NetworkUserUserAuth struct {
	// the email or phone number
	UserAuth string `json:"user_auth,omitempty"`
	// "email" or "phone"
	AuthType string `json:"auth_type"`
}

type NetworkUserUserAuthList struct {
	exportedList[*NetworkUserUserAuth]
}

func NewNetworkUserUserAuthList() *NetworkUserUserAuthList {
	return &NetworkUserUserAuthList{
		exportedList: *newExportedList[*NetworkUserUserAuth](),
	}
}

type BlockedLocation struct {
	LocationId   *Id          `json:"location_id"`
	LocationName string       `json:"location_name"`
	LocationType LocationType `json:"location_type"`
	CountryCode  string       `json:"country_code"`
}

type BlockedLocationsList struct {
	exportedList[*BlockedLocation]
}

func NewBlockedLocationsList() *BlockedLocationsList {
	return &BlockedLocationsList{
		exportedList: *newExportedList[*BlockedLocation](),
	}
}

type CountryMultiplier struct {
	CountryLocationId     *Id     `json:"country_location_id"`
	Country               string  `json:"country"`
	CountryCode           string  `json:"country_code"`
	ReliabilityMultiplier float64 `json:"reliability_multiplier"`
}

type CountryMultiplierList struct {
	exportedList[*CountryMultiplier]
}

func NewCountryMultiplierList() *CountryMultiplierList {
	return &CountryMultiplierList{
		exportedList: *newExportedList[*CountryMultiplier](),
	}
}

type NetworkClientInfoList struct {
	exportedList[*NetworkClientInfo]
}

func NewNetworkClientInfoList() *NetworkClientInfoList {
	return &NetworkClientInfoList{
		exportedList: *newExportedList[*NetworkClientInfo](),
	}
}

type NetworkClientConnectionList struct {
	exportedList[*NetworkClientConnection]
}

func NewNetworkClientConnectionList() *NetworkClientConnectionList {
	return &NetworkClientConnectionList{
		exportedList: *newExportedList[*NetworkClientConnection](),
	}
}

type OpenVpnProfileList struct {
	exportedList[*OpenVpnProfile]
}

func NewOpenVpnProfileList() *OpenVpnProfileList {
	return &OpenVpnProfileList{
		exportedList: *newExportedList[*OpenVpnProfile](),
	}
}

type TransferBalanceList struct {
	exportedList[*TransferBalance]
}

func NewTransferBalanceList() *TransferBalanceList {
	return &TransferBalanceList{
		exportedList: *newExportedList[*TransferBalance](),
	}
}

type SubscriptionList struct {
	exportedList[*Subscription]
}

func NewSubscriptionList() *SubscriptionList {
	return &SubscriptionList{
		exportedList: *newExportedList[*Subscription](),
	}
}

type NetworkSpaceList struct {
	exportedList[*NetworkSpace]
}

func NewNetworkSpaceList() *NetworkSpaceList {
	return &NetworkSpaceList{
		exportedList: *newExportedList[*NetworkSpace](),
	}
}

type ProvideSecretKeyList struct {
	exportedList[*ProvideSecretKey]
}

func NewProvideSecretKeyList() *ProvideSecretKeyList {
	return &ProvideSecretKeyList{
		exportedList: *newExportedList[*ProvideSecretKey](),
	}
}

type ContractDetailsList struct {
	exportedList[*ContractDetails]
}

func NewContractDetailsList() *ContractDetailsList {
	return &ContractDetailsList{
		exportedList: *newExportedList[*ContractDetails](),
	}
}

type BlockActionOverrideList struct {
	exportedList[*BlockActionOverride]
}

func NewBlockActionOverrideList() *BlockActionOverrideList {
	return &BlockActionOverrideList{
		exportedList: *newExportedList[*BlockActionOverride](),
	}
}

type BlockActionList struct {
	exportedList[*BlockAction]
}

func NewBlockActionList() *BlockActionList {
	return &BlockActionList{
		exportedList: *newExportedList[*BlockAction](),
	}
}

type DnsLookupList struct {
	exportedList[*DnsLookup]
}

func NewDnsLookupList() *DnsLookupList {
	return &DnsLookupList{
		exportedList: *newExportedList[*DnsLookup](),
	}
}

type ThroughputPointList struct {
	exportedList[*ThroughputPoint]
}

func NewThroughputPointList() *ThroughputPointList {
	return &ThroughputPointList{
		exportedList: *newExportedList[*ThroughputPoint](),
	}
}

type NetworkPeerList struct {
	exportedList[*NetworkPeer]
}

func NewNetworkPeerList() *NetworkPeerList {
	return &NetworkPeerList{
		exportedList: *newExportedList[*NetworkPeer](),
	}
}

type RegionalDnsServerList struct {
	exportedList[*RegionalDnsServer]
}

func NewRegionalDnsServerList() *RegionalDnsServerList {
	return &RegionalDnsServerList{
		exportedList: *newExportedList[*RegionalDnsServer](),
	}
}

type LeaderboardEarnersList struct {
	exportedList[*LeaderboardEarner]
}

type PointsLeaderboardRowList struct {
	exportedList[*PointsLeaderboardRow]
}

func NewPointsLeaderboardRowList() *PointsLeaderboardRowList {
	return &PointsLeaderboardRowList{
		exportedList: *newExportedList[*PointsLeaderboardRow](),
	}
}

type AccountPointsList struct {
	exportedList[*AccountPoint]
}

type StripePaymentIntent struct {
	SubscriptionType string `json:"subscription_type"` // should be "monthly" or "yearly"
	ClientSecret     string `json:"client_secret"`
}

type StripePaymentIntentList struct {
	exportedList[*StripePaymentIntent]
}

type RedeemedBalanceCode struct {
	BalanceCodeId    *Id   `json:"balance_code_id"`
	BalanceByteCount int64 `json:"balance_byte_count"`
	RedeemTime       *Time `json:"redeem_time"`
	// for a gift code, the end of its year of Pro, which may be queued after
	// a paid Pro period
	EndTime *Time  `json:"end_time"`
	Secret  string `json:"secret"`
	// Kind is what the code granted: BalanceCodeKindData, or
	// BalanceCodeKindProGift for a gift code's year of Pro (with
	// BalanceByteCount 0). A code from a server that predates gift codes
	// decodes as BalanceCodeKindData.
	Kind string `json:"kind"`
	// ProDays is the days of Pro a gift code granted (365); 0 for a data code.
	ProDays int64 `json:"pro_days"`
}

// UnmarshalJSON reads a code without `kind`, from a server that predates
// gift codes, as a data code.
func (self *RedeemedBalanceCode) UnmarshalJSON(b []byte) error {
	// plain has the fields and none of the methods
	type plain RedeemedBalanceCode
	var code plain
	if err := json.Unmarshal(b, &code); err != nil {
		return err
	}
	if code.Kind == "" {
		code.Kind = BalanceCodeKindData
	}
	*self = RedeemedBalanceCode(code)
	return nil
}

type RedeemedBalanceCodeList struct {
	exportedList[*RedeemedBalanceCode]
}

func NewRedeemedBalanceCodeList() *RedeemedBalanceCodeList {
	return &RedeemedBalanceCodeList{
		exportedList: *newExportedList[*RedeemedBalanceCode](),
	}
}

type PublicAccountApiKey struct {
	Id         *Id    `json:"id"`
	Name       string `json:"name"`
	CreateTime *Time  `json:"create_time"`
	// what the key may do, when it expires and who made it, by user id. Nil
	// for a key made before the server kept them, which has its creator's
	// whole reach and never expires.
	Scopes     *StringList `json:"scopes,omitempty"`
	ExpireTime *Time       `json:"expire_time,omitempty"`
	Creator    *Id         `json:"creator,omitempty"`
	// an agent key's policy, its revoke included (api_agent_key.go); nil for
	// a key without one
	Agent *AgentKeyPolicy `json:"agent,omitempty"`
}

type PublicAccountApiKeyList struct {
	exportedList[*PublicAccountApiKey]
}
