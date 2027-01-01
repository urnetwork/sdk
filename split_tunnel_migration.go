//go:build !sidecar_page

package sdk

// split_tunnel_migration.go -- brings a device's stored split tunnel rules into
// the one model (SPLIT-TUNNEL.md, "Storage and migration"). Each app calls
// LocalState.MigrateSplitTunnelRules once per start for the signed-in space,
// before it creates the space's device, so the device reads the migrated
// list. It is idempotent, and it never changes a rule's meaning:
//
//   - Android's stored app decisions (and every platform's rules) already are
//     the model: their bytes are read as they are, and a rule is never
//     rewritten. A rule stored before AppIdKind reads as the platform's own
//     identity.
//   - A rule with both hosts and apps is split in two, the host rule keeping
//     the id. connect applies the hosts to every app, and the platform the
//     apps, so the two rules do exactly what the one did.
//   - The platform's built-in bypass apps become explicit bypass rules with
//     origin "default", shown and editable like any rule: Android's MainService
//     defaultExcludedPackageNames, which bypassed the VPN with no rule and no
//     row, and Android Auto (owner, 2026-12-30). Each is added once, a new one
//     at the first start of the version that has it: a default the user removed
//     or changed stays as the user left it. An app the user already has a
//     rule for keeps the user's rule.
//   - Linux's "(outside VPN)" launchers, the excluded apps Linux kept outside
//     the model, come in once as bypass rules with origin "import"
//     (legacyBypassAppIds, the launchers' desktop ids, which the Linux app
//     reads from its own files).
//
// A sign-out removes the rules and the record of what was added with the rest
// of the space's local state (owner, 2026-10-02: logout wipes settings until
// rules sync network-wide), so the next sign-in starts from the defaults.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// The record of what the migration added, beside the rules.
const splitTunnelMigrationFileName = ".split_tunnel_migration"

// The apps the migration makes default bypass rules for: those Android bypassed
// with no rule before the model (MainService.kt defaultExcludedPackageNames,
// until 2026-12-21), and Android Auto.
var splitTunnelDefaultBypassApps = map[string][]string{
	SplitAppIdKindAndroidPackage: {
		"com.discord",
		// session
		"network.loki.messenger",
		// solana mobile
		"com.solanamobile.dappstore",
		"com.solanamobile.wallet",
		// grass
		"io.getgrass.www",
		// spectrum
		"com.TWCableTV",
		"com.spectrum.access",
		"com.brighthouse.mybhn",
		"com.twcable.twcnews",
		"com.spectrum.tv.android.tvsa",
		"com.twcsports.android",
		"com.charter.university",
		// Android Auto (owner, 2026-12-30). Without a cable it ties its
		// connection to the car's Wi-Fi, which has no internet and so isn't the
		// phone's default network. Android refuses an app inside a VPN that
		// step, whatever the VPN's routes are (netd NetworkController,
		// checkUserNetworkAccessLocked; VpnService.Builder.allowBypass would
		// lift it, for every app)
		splitTunnelAndroidAutoPackage,
	},
}

const splitTunnelAndroidAutoPackage = "com.google.android.projection.gearhead"

// The apps the migration adds as default bypass rules on a platform of
// `appIdKind`.
func SplitTunnelDefaultBypassApps(appIdKind string) *StringList {
	apps := NewStringList()
	apps.addAll(splitTunnelDefaultBypassApps[appIdKind]...)
	return apps
}

type splitTunnelMigrationRecord struct {
	// the default apps added once, by identity, whether a rule was added or
	// the user's own rule was kept
	SeededAppIds map[string][]string `json:"seeded_app_ids,omitempty"`
	// the identities whose platform store was imported
	Imported map[string]bool `json:"imported,omitempty"`
}

// Migrates the space's stored rules for the platform (see the file comment).
// legacyBypassAppIds are the apps the platform kept outside the tunnel in its
// own store, imported once; nil when it has none. Dropped while signed out.
func (self *LocalState) MigrateSplitTunnelRules(capabilities *SplitTunnelCapabilities, legacyBypassAppIds *StringList) error {
	return self.writeSignedIn(func() error {
		return self.migrateSplitTunnelRulesWithLock(capabilities, legacyBypassAppIds, time.Now())
	})
}

func (self *LocalState) migrateSplitTunnelRulesWithLock(capabilities *SplitTunnelCapabilities, legacyBypassAppIds *StringList, now time.Time) error {
	if capabilities == nil {
		capabilities = NewSplitTunnelCapabilities("", 0)
	}
	stored := self.GetBlockActionOverrides()
	overrides := []*BlockActionOverride{}
	if stored != nil {
		overrides = stored.getAll()
	}
	record := self.splitTunnelMigrationRecord()

	migrated, changed := splitMixedRules(overrides)

	kind := capabilities.AppIdKind
	recordChanged := false
	if kind != "" && capabilities.HasAppRules() {
		ruled := map[string]bool{}
		for _, override := range migrated {
			if override.AppIds == nil || !capabilities.ownsAppIdKind(override.AppIdKind) {
				continue
			}
			for _, appId := range override.AppIds.getAll() {
				ruled[splitAppIdKey(kind, appId)] = true
			}
		}

		if record.SeededAppIds == nil {
			record.SeededAppIds = map[string][]string{}
		}
		seeded := record.SeededAppIds[kind]
		for _, appId := range splitTunnelDefaultBypassApps[kind] {
			if slices.Contains(seeded, appId) {
				continue
			}
			seeded = append(seeded, appId)
			recordChanged = true
			key := splitAppIdKey(kind, appId)
			if ruled[key] {
				continue
			}
			ruled[key] = true
			migrated = append(migrated, newSplitAppRule(NewId(), appId, kind, SplitModeBypass, SplitRuleOriginDefault, now))
			changed = true
		}
		record.SeededAppIds[kind] = seeded

		if legacyBypassAppIds != nil && !record.Imported[kind] {
			for _, appId := range legacyBypassAppIds.getAll() {
				key := splitAppIdKey(kind, appId)
				if appId == "" || ruled[key] || capabilities.isSelf(appId) {
					continue
				}
				ruled[key] = true
				migrated = append(migrated, newSplitAppRule(NewId(), appId, kind, SplitModeBypass, SplitRuleOriginImport, now))
				changed = true
			}
			if record.Imported == nil {
				record.Imported = map[string]bool{}
			}
			record.Imported[kind] = true
			recordChanged = true
		}
	}

	if changed {
		list := NewBlockActionOverrideList()
		list.addAll(migrated...)
		if err := self.SetBlockActionOverrides(list); err != nil {
			return err
		}
	}
	if recordChanged {
		recordBytes, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if err := writeLocalStateFile(filepath.Join(self.localStorageDir, splitTunnelMigrationFileName), recordBytes); err != nil {
			return err
		}
	}
	return nil
}

func (self *LocalState) splitTunnelMigrationRecord() *splitTunnelMigrationRecord {
	record := &splitTunnelMigrationRecord{}
	recordBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, splitTunnelMigrationFileName))
	if err == nil {
		if json.Unmarshal(recordBytes, record) != nil {
			record = &splitTunnelMigrationRecord{}
		}
	}
	return record
}

// Splits each rule with both hosts and apps into a host rule, which keeps the
// id, and an app rule with a new id, in place. Every other rule is kept as it
// is, the same value.
func splitMixedRules(overrides []*BlockActionOverride) ([]*BlockActionOverride, bool) {
	out := make([]*BlockActionOverride, 0, len(overrides))
	changed := false
	for _, override := range overrides {
		if override == nil {
			continue
		}
		if SplitRuleKindOf(override) != SplitRuleKindMixed {
			out = append(out, override)
			continue
		}
		changed = true
		hostRule := *override
		hostRule.AppIds = nil
		hostRule.AppIdKind = ""
		appRule := &BlockActionOverride{
			OverrideId:    NewId(),
			AppIds:        override.AppIds,
			RouteOverride: copyRouteOverride(override.RouteOverride),
			AppIdKind:     override.AppIdKind,
			Origin:        override.Origin,
			ModifiedTime:  override.ModifiedTime,
		}
		out = append(out, &hostRule, appRule)
	}
	return out, changed
}
