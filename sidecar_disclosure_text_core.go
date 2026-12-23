//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
)

// The disclosure id of owner's policy, in the language SetDisclosureLocale set. A policy without it, or with an empty
// text, is a failed read: nothing the person could have read may be acknowledged.
func readSidecarDisclosureText(ctx context.Context, owner *Sidecar, id string) (*SidecarDisclosureText, error) {
	args := *owner.computeArgs()
	args.ctx = ctx
	list, err := sidecarDisclosureList(&args, owner.disclosureMemoryOf())
	if err != nil {
		return nil, err
	}
	return sidecarDisclosureTextIn(list, id)
}
