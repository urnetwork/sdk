//go:build !js

// The VPN component's side of the private names' hand-over (device_sidecar_channel_names.go; §12.9): a forwarding role
// keeps the zones in its sealed store beside its setup, so its Forwarder starts with them after a restart while no app
// runs, and gives a change to the Forwarder running, which compiles once for it. The role's bridge reads the same zones
// while it has no state in force, so a private name then waits on the device (BridgeSettings.WaitingNameZones). The role
// and its Forwarder share one copy. Safe for concurrent use.

package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// What the sealed store keeps of a hand-over.
type deviceForwardNameZones struct {
	Zones []string `json:"zones"`
	// nil while the app has read no zone
	PublishedNames []string `json:"published_names"`
}

// The app's hand-over for its network's role (§12.9, §18.6's names row): the network's label landed, or its alias was
// chosen, changed or released, after the hand-off. Refused with none, since a label known once stays, and before the
// network's own hand-off, as a witness is.
func (self *deviceLocalForwardingHost) nameZones(names *DeviceRemoteForwardingNameZones) error {
	if names != nil && len(names.Zones) == 0 {
		return fmt.Errorf("%w: none", sidecar.ErrForwarderNameZones)
	}
	if err := names.check(); err != nil {
		return err
	}
	if err := self.beginWork(); err != nil {
		return err
	}
	defer self.work.Done()
	role, err := self.role(names.NetworkId, false)
	if err != nil {
		return err
	}
	if role == nil {
		return errDeviceBridgeLegacy
	}
	if err := sidecar.CheckForwarderNameZones(names.Zones, role.settings.Forwarder); err != nil {
		return err
	}
	role.setupLock.Lock()
	defer role.setupLock.Unlock()
	return role.takeNameZones(names)
}

// Keeps names, written only where they differ from the ones kept, and gives them to the Forwarder running. Published
// names the app has not read yet are the ones kept. Under setupLock.
func (self *deviceLocalForwarding) takeNameZones(names *DeviceRemoteForwardingNameZones) error {
	self.stateLock.Lock()
	sealed := self.sealed
	self.stateLock.Unlock()
	if sealed == nil {
		return errors.New("the forwarding store is closed")
	}
	if setup, err := readDeviceForwardRecord(sealed, deviceForwardSetupName); err != nil {
		return err
	} else if setup == nil {
		return errors.New("no hand-off is kept")
	}
	// a record that does not read is replaced
	keptBytes, _ := readDeviceForwardRecord(sealed, deviceForwardNameZonesName)
	taken := &deviceForwardNameZones{Zones: names.Zones}
	if names.PublishedNamesKnown {
		taken.PublishedNames = append([]string{}, names.PublishedNames...)
	} else {
		kept := &deviceForwardNameZones{}
		if json.Unmarshal(keptBytes, kept) == nil {
			taken.PublishedNames = kept.PublishedNames
		}
	}
	takenBytes, err := json.Marshal(taken)
	if err != nil {
		return err
	}
	if !bytes.Equal(takenBytes, keptBytes) {
		err = sealed.Write(deviceForwardNameZonesName, func(writer io.Writer) error {
			_, err := writer.Write(takenBytes)
			return err
		})
	}
	// a store that failed holds back no name: the error has the app hand them again
	held := taken.bridgeNameZones()
	self.heldNameZones.Store(held)
	if forwarder := self.currentForwarder(); forwarder != nil {
		forwarder.SetNameZones(held)
	}
	return err
}

// The zones a private name waits under while the role's bridge has no state in force, and the labels the network's zone
// publishes, nil while the app has not read them (BridgeSettings.WaitingNameZones).
func (self *deviceLocalForwarding) waitingNameZones() (zones []string, publishedNames []string) {
	if held := self.heldNameZones.Load(); held != nil {
		return held.Zones, held.PublishedNames
	}
	return nil, nil
}

// The zones sealed keeps: nil for none, and for a record that does not read, which the app's next start replaces.
func (self *deviceLocalForwarding) keptNameZones(sealed sidecardevice.PostureStore) *sidecar.BridgeNameZones {
	keptBytes, err := readDeviceForwardRecord(sealed, deviceForwardNameZonesName)
	kept := &deviceForwardNameZones{}
	if err == nil && keptBytes != nil {
		err = json.Unmarshal(keptBytes, kept)
	}
	if err != nil {
		self.log.Infof("[forward]%s the private names' zones did not read: %v\n", self.networkId, err)
		return nil
	}
	if len(kept.Zones) == 0 {
		return nil
	}
	return kept.bridgeNameZones()
}

func (self *deviceForwardNameZones) bridgeNameZones() *sidecar.BridgeNameZones {
	return &sidecar.BridgeNameZones{Zones: self.Zones, PublishedNames: self.PublishedNames}
}
