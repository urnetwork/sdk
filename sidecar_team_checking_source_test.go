//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Each change is told once, a read that fails says nothing about the check, and the check is asked for often only
// while it runs.
func TestSidecarTeamFollowsTheCheckOfTheLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		settings := defaultSidecarTeamSourceSettings()
		at := func(done int64) *SidecarTeamChecking { return &SidecarTeamChecking{DoneCount: done, TotalCount: 300} }
		answers := []*SidecarTeamChecking{nil, at(100), at(100), nil, at(200), nil, nil}
		failsAt := 3
		reads, told, start := []time.Duration{}, []int64{}, time.Now()
		sidecarTeamFollowChecking(ctx, settings, func(ctx context.Context) (*SidecarTeamChecking, error) {
			reads = append(reads, time.Since(start))
			i := len(reads) - 1
			if len(answers) <= i {
				cancel()
				return nil, ctx.Err()
			}
			if i == failsAt {
				return nil, errors.New("the daemon doesn't answer")
			}
			return answers[i], nil
		}, func(checking *SidecarTeamChecking) {
			if checking == nil {
				told = append(told, -1)
				return
			}
			told = append(told, checking.DoneCount)
		})
		if want := []int64{100, 200, -1}; !slices.Equal(told, want) {
			t.Errorf("told %v, want %v", told, want)
		}
		idle, often := settings.CheckingIdleInterval, settings.CheckingInterval
		want := []time.Duration{0, idle, idle + often, idle + 2*often, idle + 3*often, idle + 4*often, 2*idle + 4*often, 3*idle + 4*often}
		if !slices.Equal(reads, want) {
			t.Errorf("read at %v, want %v", reads, want)
		}
	})
}

// The field and what it holds are ur's.
func TestSidecarTeamRemoteCheckingMatchesUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_daemon.go"))
	for declaration, fields := range map[string][]string{
		"urNetworkStatus":  {`json:"network_id"`, `json:"config_checking,omitempty"`},
		"urConfigChecking": {`json:"done"`, `json:"total"`},
	} {
		for _, field := range fields {
			if !strings.Contains(cli[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}
