//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"sync"

	"github.com/urnetwork/connect"
)

type IsNetworkUserLoadingListener interface {
	StateChanged(bool)
}

type NetworkUserListener interface {
	StateChanged()
}

type NetworkUserUpdateErrorListener interface {
	Message(string)
}

type IsNetworkUserUpdatingListener interface {
	StateChanged(bool)
}

type NetworkUserUpdateSuccessListener interface {
	Success()
}

// `model.NetworkUser` (the per-auth-type arrays `sso_auths`, `wallet_auths`
// and `seedphrase_auths` are not modeled here)
type NetworkUser struct {
	// the wire name is `user_id` (an earlier tag, `userId`, never matched the
	// server and left this nil)
	UserId   *Id    `json:"user_id"`
	UserName string `json:"user_name"`
	// the identity the account was created with. An account created with a
	// wallet, a seed phrase or as a guest has none, even after it adds an email
	// or phone; for a Google or Apple account it is the provider's email,
	// which has no password. UserAuths lists the password sign-ins.
	UserAuth      string      `json:"user_auth,omitempty"`
	Verified      bool        `json:"verified"`
	AuthType      string      `json:"auth_type"`
	NetworkName   string      `json:"network_name"`
	WalletAddress string      `json:"wallet_address,omitempty"`
	AuthTypes     *StringList `json:"auth_types,omitempty"`
	// the account's email and phone password sign-ins, including those added
	// after the account was created. A password reset rewrites these, so
	// Change password is offered at one of their addresses. Absent when the
	// account has none.
	UserAuths *NetworkUserUserAuthList `json:"user_auths,omitempty"`
	// as the controller publishes the user: later whenever the user changes,
	// its sign-ins alone included (snapshot_versions.go); 0 from the api
	Version int64 `json:"-"`
}

type NetworkUserViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device
	// api-only (NewNetworkUserViewControllerWithApi): no device, the same
	// controller over the network space api. Exactly one of device / api.
	api *Api

	stateLock sync.Mutex

	networkUser *NetworkUser
	isLoading   bool
	isUpdating  bool
	// the published users' versions
	networkUserVersions snapshotVersions

	isLoadingListener                *connect.CallbackList[IsNetworkUserLoadingListener]
	networkUserListener              *connect.CallbackList[NetworkUserListener]
	networkUserUpdateErrorListener   *connect.CallbackList[NetworkUserUpdateErrorListener]
	isUpdatingListener               *connect.CallbackList[IsNetworkUserUpdatingListener]
	networkUserUpdateSuccessListener *connect.CallbackList[NetworkUserUpdateSuccessListener]
}

func newNetworkUserViewController(ctx context.Context, device Device) *NetworkUserViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &NetworkUserViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		networkUser: nil,

		isLoadingListener:                connect.NewCallbackList[IsNetworkUserLoadingListener](),
		networkUserListener:              connect.NewCallbackList[NetworkUserListener](),
		networkUserUpdateErrorListener:   connect.NewCallbackList[NetworkUserUpdateErrorListener](),
		isUpdatingListener:               connect.NewCallbackList[IsNetworkUserUpdatingListener](),
		networkUserUpdateSuccessListener: connect.NewCallbackList[NetworkUserUpdateSuccessListener](),
	}
	return vc
}

// NewNetworkUserViewControllerWithApi opens the profile controller over an api
// with no device; the caller owns Close.
func NewNetworkUserViewControllerWithApi(ctx context.Context, api *Api) *NetworkUserViewController {
	vc := newNetworkUserViewController(ctx, nil)
	vc.api = api
	return vc
}

func (vc *NetworkUserViewController) getApi() *Api {
	if vc.api != nil {
		return vc.api
	}
	return vc.device.GetApi()
}

func (vc *NetworkUserViewController) Start() {
	go connect.HandleError(vc.FetchNetworkUser)
}

func (vc *NetworkUserViewController) Stop() {}

func (vc *NetworkUserViewController) Close() {
	deviceLog(vc.device).Info("[nuvc]close")

	vc.cancel()
}

func (vc *NetworkUserViewController) setIsLoading(isLoading bool) {
	func() {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		vc.isLoading = isLoading
	}()
	vc.isLoadingChanged(isLoading)
}

func (vc *NetworkUserViewController) isLoadingChanged(isLoading bool) {
	for _, listener := range vc.isLoadingListener.Get() {
		connect.HandleError(func() {
			listener.StateChanged(isLoading)
		})
	}
}

func (vc *NetworkUserViewController) AddIsLoadingListener(listener IsNetworkUserLoadingListener) Sub {
	callbackId := vc.isLoadingListener.Add(listener)
	return newSub(func() {
		vc.isLoadingListener.Remove(callbackId)
	})
}

func (vc *NetworkUserViewController) GetNetworkUser() *NetworkUser {
	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	return vc.networkUser
}

func (vc *NetworkUserViewController) networkUserChanged() {
	for _, listener := range vc.networkUserListener.Get() {
		connect.HandleError(func() {
			listener.StateChanged()
		})
	}
}

func (vc *NetworkUserViewController) AddNetworkUserListener(listener NetworkUserListener) Sub {
	callbackId := vc.networkUserListener.Add(listener)
	return newSub(func() {
		vc.networkUserListener.Remove(callbackId)
	})
}

func (self *NetworkUserViewController) setNetworkUser(nu *NetworkUser) {
	if nu != nil {
		nu.Version = self.networkUserVersions.of(nu)
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.networkUser = nu
	}()

	self.networkUserChanged()
}

func (self *NetworkUserViewController) FetchNetworkUser() {
	// check-and-set under the lock so concurrent callers don't both proceed
	enter := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.isLoading {
			self.isLoading = true
			enter = true
		}
	}()
	if !enter {
		return
	}
	self.isLoadingChanged(true)

	self.getApi().GetNetworkUser(GetNetworkUserCallback(connect.NewApiCallback[*GetNetworkUserResult](
		func(result *GetNetworkUserResult, err error) {

			if err != nil {
				deviceLog(self.device).Infof("[nuvc]fetchNetworkUser err=%s", err)
				self.setIsLoading(false)
				return
			}

			if result.Error != nil {
				deviceLog(self.device).Infof("[nuvc]fetchNetworkUser response err=%s", result.Error.Message)
				self.setIsLoading(false)
				return
			}

			networkUser := &NetworkUser{
				UserId:        result.NetworkUser.UserId,
				UserName:      result.NetworkUser.UserName,
				UserAuth:      result.NetworkUser.UserAuth,
				Verified:      result.NetworkUser.Verified,
				AuthType:      result.NetworkUser.AuthType,
				NetworkName:   result.NetworkUser.NetworkName,
				WalletAddress: result.NetworkUser.WalletAddress,
				AuthTypes:     result.NetworkUser.AuthTypes,
				UserAuths:     result.NetworkUser.UserAuths,
			}

			self.setNetworkUser(networkUser)
			self.setIsLoading(false)

		})))
}

func (vc *NetworkUserViewController) sendNetworkUserUpdateError(msg string) {
	for _, listener := range vc.networkUserUpdateErrorListener.Get() {
		connect.HandleError(func() {
			listener.Message(msg)
		})
	}
}

func (self *NetworkUserViewController) AddNetworkUserUpdateErrorListener(listener NetworkUserUpdateErrorListener) Sub {
	callbackId := self.networkUserUpdateErrorListener.Add(listener)
	return newSub(func() {
		self.networkUserUpdateErrorListener.Remove(callbackId)
	})
}

func (vc *NetworkUserViewController) emitNetworkUserUpdateSuccess() {
	for _, listener := range vc.networkUserUpdateSuccessListener.Get() {
		connect.HandleError(func() {
			listener.Success()
		})
	}
}

func (self *NetworkUserViewController) AddNetworkUserUpdateSuccessListener(listener NetworkUserUpdateSuccessListener) Sub {
	callbackId := self.networkUserUpdateSuccessListener.Add(listener)
	return newSub(func() {
		self.networkUserUpdateSuccessListener.Remove(callbackId)
	})
}

func (self *NetworkUserViewController) setIsNetworkUserUpdating(updating bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.isUpdating = updating
	}()
	self.isNetworkUserUpdating(updating)
}

func (self *NetworkUserViewController) isNetworkUserUpdating(updating bool) {
	for _, listener := range self.isUpdatingListener.Get() {
		connect.HandleError(func() {
			listener.StateChanged(updating)
		})
	}
}

func (self *NetworkUserViewController) AddIsUpdatingListener(listener IsNetworkUserUpdatingListener) Sub {
	callbackId := self.isUpdatingListener.Add(listener)
	return newSub(func() {
		self.isUpdatingListener.Remove(callbackId)
	})
}

func (self *NetworkUserViewController) UpdateNetworkUser(networkName string) {
	// check-and-set under the lock so concurrent callers don't both proceed
	enter := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.isUpdating {
			self.isUpdating = true
			enter = true
		}
	}()
	if !enter {
		return
	}
	self.isNetworkUserUpdating(true)

	self.getApi().NetworkUserUpdate(
		&NetworkUserUpdateArgs{
			NetworkName: networkName,
		},
		NetworkUserUpdateCallback(connect.NewApiCallback[*NetworkUserUpdateResult](
			func(result *NetworkUserUpdateResult, err error) {

				if err != nil {
					self.sendNetworkUserUpdateError("An error occurred updating your profile")
					self.setIsNetworkUserUpdating(false)
					return
				}

				if result.Error != nil {
					self.sendNetworkUserUpdateError(result.Error.Message)
					self.setIsNetworkUserUpdating(false)
					return
				}

				self.emitNetworkUserUpdateSuccess()
				self.setIsNetworkUserUpdating(false)

			}),
		))

}
