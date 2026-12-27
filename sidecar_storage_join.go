//go:build !ios_extension && !js

// An app's side of a device's join of another store of its network (sidecar DESIGN §18.5, §7.9's D-TEAM-37; DESIGN-UI's
// ST7: "it joins first, before anything moves"): the stores found, the safety number a person compares with the one
// `ur approve device` shows on a device of that store, and their yes or no. What this device kept itself then waits in
// Migrations. The core does the joining (sidecar's storage_join.go), and a remote-mode app drives its daemon's.
package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as their owner names them.
const (
	sidecarControlMethodStorageJoinStatus = "storage.join_status"
	sidecarControlMethodStorageJoin       = "storage.join"
)

// storage.join_status's and storage.join's params.
type sidecarControlStorageJoinParams struct {
	Network string `json:"network,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
	Holder  string `json:"holder,omitempty"`
	Number  string `json:"number,omitempty"`
	Decline bool   `json:"decline,omitempty"`
}

// What a join's calls reach: the core in this process, or ur daemon.
type sidecarStorageJoins interface {
	storeJoin(ctx context.Context, refresh bool) (*sidecar.StoreJoinReport, error)
	// The person's word on the store holderId names: number compared equal, or a no.
	judgeStoreJoin(ctx context.Context, holderId *Id, number string, decline bool) (*sidecar.StoreJoinReport, error)
}

// See sidecarStorageJoins.
func (self *sidecarStorageLocalBackend) storeJoin(_ context.Context, refresh bool) (report *sidecar.StoreJoinReport, err error) {
	err = self.work(func() (err error) {
		if refresh {
			self.local.RefreshStoreJoin()
		}
		report, err = self.local.StoreJoinReport()
		return err
	})
	return report, sidecarStorageLocalErr(err)
}

// See sidecarStorageJoins.
func (self *sidecarStorageLocalBackend) judgeStoreJoin(_ context.Context, holderId *Id, number string, decline bool) (report *sidecar.StoreJoinReport, err error) {
	err = self.work(func() (err error) {
		if decline {
			err = self.local.DeclineStoreJoin(*sidecarCoreIdOf(holderId), sidecar.SidecarActConfirmed)
		} else {
			err = self.local.ConfirmStoreJoin(*sidecarCoreIdOf(holderId), number, sidecar.SidecarActConfirmed)
		}
		if err == nil {
			report, err = self.local.StoreJoinReport()
		}
		return err
	})
	return report, sidecarStorageLocalErr(err)
}

// See sidecarStorageJoins.
func (self *sidecarStorageRemoteBackend) storeJoin(ctx context.Context, refresh bool) (*sidecar.StoreJoinReport, error) {
	report := &sidecar.StoreJoinReport{}
	params := &sidecarControlStorageJoinParams{Network: self.network(), Refresh: refresh}
	if err := self.remote.call(ctx, sidecarControlMethodStorageJoinStatus, params, false, report); err != nil {
		return nil, err
	}
	return report, nil
}

// See sidecarStorageJoins.
func (self *sidecarStorageRemoteBackend) judgeStoreJoin(ctx context.Context, holderId *Id, number string, decline bool) (*sidecar.StoreJoinReport, error) {
	report := &sidecar.StoreJoinReport{}
	params := &sidecarControlStorageJoinParams{Network: self.network(), Holder: holderId.String(), Number: number, Decline: decline}
	if err := self.remote.call(ctx, sidecarControlMethodStorageJoin, params, true, report); err != nil {
		return nil, err
	}
	return report, nil
}

// Runs call on the backend's joins and answers its report as the result's Value.
func (self *SidecarStorage) runStoreJoin(callback SidecarResultCallback, call func(ctx context.Context, joins sidecarStorageJoins) (*sidecar.StoreJoinReport, error)) {
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		joins, ok := self.backend.(sidecarStorageJoins)
		if !ok {
			self.answer(callback, "", &sidecarStorageRefusal{code: sidecarStorageRefused, message: "this app joins no store"})
			return nil
		}
		value := []byte{}
		report, err := call(ctx, joins)
		if err == nil {
			value, err = json.Marshal(report)
		}
		self.answer(callback, string(value), err)
		return nil
	})
}

// This device's join of another store of its network: Value is JSON with sidecar_id, stage ("idle", "offline",
// "compare", "admission" or "joined"), lists, joined and hosted once it joined, and candidates, each store found with its
// holder, the safety_number to compare, whether it is confirmed, declined or admitted, and hosted for the network's
// hosted storage. refresh looks for the stores again now; a screen reads it again while it is open. storage.join_status.
func (self *SidecarStorage) GetStoreJoin(refresh bool, callback SidecarResultCallback) {
	self.runStoreJoin(callback, func(ctx context.Context, joins sidecarStorageJoins) (*sidecar.StoreJoinReport, error) {
		return joins.storeJoin(ctx, refresh)
	})
}

// The person's yes to the store holderId names in GetStoreJoin, in the app's UI alone, with the number they compared
// (storage.join, confirmed): this device takes the store once it is admitted there too. Another number than the one
// shown declines the store and answers STORAGE_REFUSED. Value as GetStoreJoin's.
func (self *SidecarStorage) ConfirmStoreJoin(holderId *Id, safetyNumber string, callback SidecarResultCallback) {
	if holderId == nil || safetyNumber == "" {
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a store's holder and the number compared are required"})
		return
	}
	self.runStoreJoin(callback, func(ctx context.Context, joins sidecarStorageJoins) (*sidecar.StoreJoinReport, error) {
		report, err := joins.judgeStoreJoin(ctx, holderId, safetyNumber, false)
		if err == nil {
			self.Refresh()
		}
		return report, err
	})
}

// The person's no to the store holderId names (storage.join, confirmed): nothing of it is joined, for as long as the
// app runs. Value as GetStoreJoin's.
func (self *SidecarStorage) DeclineStoreJoin(holderId *Id, callback SidecarResultCallback) {
	if holderId == nil {
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a store's holder is required"})
		return
	}
	self.runStoreJoin(callback, func(ctx context.Context, joins sidecarStorageJoins) (*sidecar.StoreJoinReport, error) {
		return joins.judgeStoreJoin(ctx, holderId, "", true)
	})
}
