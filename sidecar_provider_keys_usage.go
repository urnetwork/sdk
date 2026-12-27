//go:build !ios_extension && !js

package sdk

// sidecar_provider_keys_usage.go -- what the person's provider keys were used
// for, from their own record (DESIGN-THIRD-PASS §56.6). ur.io's page has no such
// read.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func (self *sidecarProviderKeysCoreSource) usage(ctx context.Context) ([]*sidecarProviderKeyUse, error) {
	usages, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyUsages, error) {
		return core.ProviderKeyUsage(ctx)
	}, sidecarControlMethodProviderKeyUsage, false, func(network string) any {
		return &sidecarProviderKeyListParams{Network: network}
	})
	if err != nil {
		return nil, sidecarProviderKeysReadError(err)
	}
	uses := []*sidecarProviderKeyUse{}
	for _, row := range usages.Rows {
		if row == nil {
			return nil, errSidecarProviderKeys
		}
		uses = append(uses, &sidecarProviderKeyUse{
			slug: row.Slug, model: row.Model, month: sidecarProviderKeySpanOf(&row.Month), allTime: sidecarProviderKeySpanOf(&row.AllTime),
		})
	}
	return uses, nil
}

func sidecarProviderKeySpanOf(count *sidecar.ProviderKeyUsageCount) sidecarProviderKeySpan {
	return sidecarProviderKeySpan{
		nanoUsd: sidecarCountOf(count.CostNanoUsd), inputTokens: sidecarCountOf(count.InputTokens), outputTokens: sidecarCountOf(count.OutputTokens),
		notReported: sidecarCountOf(count.NotReported),
	}
}
