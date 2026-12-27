//go:build !ios_extension && !js

package sdk

// sidecar_kept_purchases_erase.go -- the purchases that this device keeps of a person in a
// network (sidecar_kept_purchases.go) go with what else it keeps of them:
//
//	the deletion of the account or the Team  as the server answers it, by the Api that asked
//	                                         (api_account_removal.go)
//	a network that was deleted elsewhere     with the yes on its page, and once more at the
//	                                         app's next start where that was cut off
//	"Erase this device's data"               with the networks that the person left chosen
//
// A phone has a state for each person in a network, so another person's purchases stay. A
// computer's one state doesn't say whose it is, and all of the network goes, as its question
// says.

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// Where the app of networkSpace keeps them, nil for nowhere.
func sidecarKeptPurchaseStoreOf(networkSpace *NetworkSpace) keptPurchaseStore {
	if networkSpace == nil || networkSpace.GetApi() == nil {
		return nil
	}
	return networkSpace.GetApi().keptPurchaseStore()
}

// Whether the person of owner had their state in the phone's place instance, by either of
// its names (sidecarAppPhone.place).
func sidecarKeptPurchaseIn(instance string, owner keptPurchaseOwner, head keptPurchaseHead) bool {
	networkId, err := sidecar.ParseId(owner.networkId)
	if err != nil {
		return false
	}
	if sidecar.SidecarInstanceForNetwork(networkId) == instance {
		return true
	}
	return slices.ContainsFunc([]string{head.MemberId, owner.userId}, func(text string) bool {
		memberId, err := sidecar.ParseId(text)
		return err == nil && sidecar.SidecarInstanceForMember(networkId, memberId) == instance
	})
}

// Whether the network of owner is one of networkIds, every one where they name none.
func sidecarKeptPurchaseOf(networkIds []sidecar.Id, owner keptPurchaseOwner) bool {
	return len(networkIds) == 0 || slices.ContainsFunc(networkIds, func(networkId sidecar.Id) bool {
		return networkId.String() == owner.networkId
	})
}

// Erases what store keeps of networkIds, every one where they name none, for the person
// whose state is in the phone's place instance.
func eraseSidecarKeptPurchasesIn(store keptPurchaseStore, instance string, networkIds []sidecar.Id) error {
	if store == nil {
		return nil
	}
	return store.erase(func(owner keptPurchaseOwner, _ string, head keptPurchaseHead) bool {
		return sidecarKeptPurchaseOf(networkIds, owner) && sidecarKeptPurchaseIn(instance, owner, head)
	})
}

// Takes where the app of networkSpace keeps purchases, and erases there what a yes said that
// was given or cut off before: the host has a phone's files before the app says it.
func (self *SidecarAppHost) followKeptPurchases(networkSpace *NetworkSpace) {
	store := sidecarKeptPurchaseStoreOf(networkSpace)
	if store == nil {
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.keptPurchases = store
	}()
	self.eraseEndedKeptPurchases()
}

func (self *SidecarAppHost) eraseEndedKeptPurchases() {
	store, instances := func() (keptPurchaseStore, []string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		instances := []string{}
		for instance, deletion := range self.deletions {
			if deletion.record.Confirmed || deletion.record.Erased {
				instances = append(instances, instance)
			}
		}
		return self.keptPurchases, instances
	}()
	for _, instance := range instances {
		_ = eraseSidecarKeptPurchasesIn(store, instance, nil)
	}
}

// Erases what record names, its purchases first: a record that is erased is not gone through
// again.
func (self *SidecarAppHost) eraseDeleted(record sidecarAppDeletedNetwork) error {
	store := func() keptPurchaseStore {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.keptPurchases
	}()
	if err := eraseSidecarKeptPurchasesIn(store, record.instance, nil); err != nil {
		return err
	}
	return self.platform.erase(record)
}

// Erases what this computer's app keeps of person's own purchases of a network that is gone.
// A colleague's of the same Team stay.
func eraseSidecarKeptPurchasesOfPerson(localState *LocalState, person sidecarDeletionPerson) error {
	if localState == nil || person.memberId == (sidecar.Id{}) {
		return nil
	}
	memberId := person.memberId.String()
	return localState.keptPurchases().erase(func(owner keptPurchaseOwner, _ string, head keptPurchaseHead) bool {
		return owner.networkId == person.networkId.String() && (owner.userId == memberId || head.MemberId == memberId)
	})
}

// Erases what this computer's app keeps of purchases of networkIds, every one where they
// name none.
func eraseSidecarKeptPurchases(localState *LocalState, networkIds []sidecar.Id) error {
	if localState == nil {
		return nil
	}
	return localState.keptPurchases().erase(func(owner keptPurchaseOwner, _ string, _ keptPurchaseHead) bool {
		return sidecarKeptPurchaseOf(networkIds, owner)
	})
}
