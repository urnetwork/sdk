package sdk

import (
	"slices"
	"testing"
)

// The app's previous settings commit holds authStateLock across its file
// sync. A live device answer must reach the remote before that commit ends.
// The next save still serializes with the earlier one.
func TestDeviceRemoteReadsRulesDuringAnEarlierSave(t *testing.T) {
	device, remote, _ := newGatedDeviceRemote(t)
	networkSpace := remote.networkSpace
	storage := networkSpace.GetAsyncLocalState().GetLocalState()
	rules := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("mail.example", true))
	device.SetBlockActionOverrides(rules)
	want := savedSettingsTestRuleKeys(rules)

	func() {
		storage.authStateLock.Lock()
		defer storage.authStateLock.Unlock()
		got := testingDeviceRemoteGetAfterRead(t, remote, remote.GetBlockActionOverrides)
		if !slices.Equal(savedSettingsTestRuleKeys(got), want) {
			t.Fatal("the remote did not learn the device's rules during an earlier save")
		}
	}()
	waitForSavedSettingsTestSaves(t, networkSpace)
	if !slices.Equal(savedSettingsTestRuleKeys(storage.GetBlockActionOverrides()), want) {
		t.Fatal("the learned rules did not reach the app's storage after the earlier save")
	}
}

// A delayed setter or device report still belongs to the sign-in that made
// the remote. A replacement account must keep its own settings.
func TestDeviceRemoteSettingsStayWithTheirSignIn(t *testing.T) {
	space := testingAuthClientShapeSpace(t)
	space.seedDistinctLogin(t)
	space.startRemote(t)
	if err := space.localState.Logout(); err != nil {
		t.Fatal(err)
	}
	space.seedDistinctLogin(t)
	replacement := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("new.example", true))
	if err := space.localState.SetBlockActionOverrides(replacement); err != nil {
		t.Fatal(err)
	}
	stale := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("old.example", false))
	space.remoteDevice.SetBlockActionOverrides(stale)
	waitForSavedSettingsTestSaves(t, space.networkSpace)
	if !slices.Equal(savedSettingsTestRuleKeys(space.localState.GetBlockActionOverrides()), savedSettingsTestRuleKeys(replacement)) {
		t.Fatal("the old remote saved a split rule into the new sign-in")
	}
}

// Publishing a valid startup credential also signs a previously signed-out
// space in. Its remote can save settings for that sign-in.
func TestDeviceRemoteSettingsAdmitPublishedSignIn(t *testing.T) {
	space := testingAuthClientShapeSpace(t)
	if err := space.localState.Logout(); err != nil {
		t.Fatal(err)
	}
	space.startRemote(t)
	rules := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("mail.example", true))
	space.remoteDevice.SetBlockActionOverrides(rules)
	waitForSavedSettingsTestSaves(t, space.networkSpace)
	if !slices.Equal(savedSettingsTestRuleKeys(space.localState.GetBlockActionOverrides()), savedSettingsTestRuleKeys(rules)) {
		t.Fatal("a newly signed-in remote could not save its rules")
	}
}

// A client replacement may publish without an intervening logout. That
// retires the old device's publication even within the same sign-in.
func TestDeviceRemoteSettingsRejectAReplacedClient(t *testing.T) {
	space := testingAuthClientShapeSpace(t)
	space.seedDistinctLogin(t)
	space.startRemote(t)
	replacement := testingRefreshableJwtWithMarker(t, "replacement")
	if err := space.localState.SetByClientJwtForInstance(replacement, space.instanceId); err != nil {
		t.Fatal(err)
	}
	space.remoteDevice.SetBlockActionOverrides(newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("old.example", true)))
	waitForSavedSettingsTestSaves(t, space.networkSpace)
	if space.localState.GetBlockActionOverrides() != nil {
		t.Fatal("the previous device saved split rules after the client changed")
	}
}
