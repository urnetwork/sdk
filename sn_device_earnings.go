//go:build !ios_extension && !sidecar_page

package sdk

// Earnings reads and claims run in the calling process. The packet tunnel
// only supplies the fleet-binding signatures in sn_device.go over RPC.

// claims

func (self *DeviceLocal) SnClaims(callback SnClaimsCallback) {
	self.snDevice().SnClaims(callback)
}

func (self *DeviceLocal) SnClaim(epochs *Int64List, callback SnClaimCallback) {
	self.snDevice().SnClaim(epochs, callback)
}

func (self *DeviceLocal) SnClaimTransactions(epochs *Int64List) (*SnUnsignedTxList, error) {
	return self.snDevice().SnClaimTransactions(epochs)
}

// v2 ledger

func (self *DeviceLocal) SnLedgerAccounts(callback SnLedgerAccountsCallback) {
	self.snDevice().SnLedgerAccounts(callback)
}

func (self *DeviceLocal) SnLedgerClaim(callback SnLedgerClaimCallback) {
	self.snDevice().SnLedgerClaim(callback)
}

func (self *DeviceLocal) SnLedgerClaimTransactions() (*SnLedgerUnsignedTxList, error) {
	return self.snDevice().SnLedgerClaimTransactions()
}

func (self *DeviceLocal) SnLedgerClaimTransactionsForPayer(payerAddress string) (*SnLedgerClaimTransactionsResult, error) {
	return self.snDevice().SnLedgerClaimTransactionsForPayer(payerAddress)
}

// claim relay

func (self *DeviceLocal) SnClaimStatus(callback SnClaimStatusCallback) {
	self.snDevice().SnClaimStatus(callback)
}

func (self *DeviceLocal) SnClaimNow(coldkeySs58 string, callback SnClaimNowCallback) {
	self.snDevice().SnClaimNow(coldkeySs58, callback)
}

// capture the flag

func (self *DeviceLocal) SnCtfClient(callback SnCtfClientCallback) {
	self.snDevice().SnCtfClient(callback)
}

func (self *DeviceRemote) SnClaims(callback SnClaimsCallback) {
	self.snDevice().SnClaims(callback)
}

func (self *DeviceRemote) SnClaim(epochs *Int64List, callback SnClaimCallback) {
	self.snDevice().SnClaim(epochs, callback)
}

func (self *DeviceRemote) SnClaimTransactions(epochs *Int64List) (*SnUnsignedTxList, error) {
	return self.snDevice().SnClaimTransactions(epochs)
}

func (self *DeviceRemote) SnLedgerAccounts(callback SnLedgerAccountsCallback) {
	self.snDevice().SnLedgerAccounts(callback)
}

func (self *DeviceRemote) SnLedgerClaim(callback SnLedgerClaimCallback) {
	self.snDevice().SnLedgerClaim(callback)
}

func (self *DeviceRemote) SnLedgerClaimTransactions() (*SnLedgerUnsignedTxList, error) {
	return self.snDevice().SnLedgerClaimTransactions()
}

func (self *DeviceRemote) SnLedgerClaimTransactionsForPayer(payerAddress string) (*SnLedgerClaimTransactionsResult, error) {
	return self.snDevice().SnLedgerClaimTransactionsForPayer(payerAddress)
}

// claim relay

func (self *DeviceRemote) SnClaimStatus(callback SnClaimStatusCallback) {
	self.snDevice().SnClaimStatus(callback)
}

func (self *DeviceRemote) SnClaimNow(coldkeySs58 string, callback SnClaimNowCallback) {
	self.snDevice().SnClaimNow(coldkeySs58, callback)
}

// capture the flag

func (self *DeviceRemote) SnCtfClient(callback SnCtfClientCallback) {
	self.snDevice().SnCtfClient(callback)
}
