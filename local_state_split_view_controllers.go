//go:build !ios_extension && !sidecar_page

package sdk

// The split tunnel view controllers over a space's stored rules, for an app
// with no device yet (split_rule_store.go).

// The split rules screen over the stored rules. The rules it writes apply
// when a device of the space is created. Close it with its Close.
func (self *LocalState) OpenSplitRulesViewController() *SplitRulesViewController {
	return newSplitRulesViewController(self.ctx, self.splitRules())
}

// The app rules screen over the stored rules. The rules it writes apply when
// a device of the space is created. Close it with its Close.
func (self *LocalState) OpenAppSplitViewController() *AppSplitViewController {
	return newAppSplitViewController(self.ctx, self.splitRules())
}
