//go:build !ios_extension && sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_git_source_none.go -- a build whose core has no git.

import (
	"context"
)

type sidecarGitHostsSource struct {
	owner *Sidecar
}

func (self *sidecarGitHostsSource) git(ctx context.Context) (*sidecarGitReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarGitHostsSource) follow(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarGitHostsSource) refused() (*sidecarGitEnd, error) {
	return &sidecarGitEnd{refusalId: SidecarGitRefusedUnavailable}, nil
}

func (self *sidecarGitHostsSource) setPerson(ctx context.Context, person *SidecarGitPerson) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) saveKey(ctx context.Context, replacesKey string, name string, private []byte, passphrase []byte) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) removeKey(ctx context.Context, key string) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) checkHost(ctx context.Context, text string, ownConnection bool) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) confirmHost(ctx context.Context, text string, shown *SidecarGitFingerprint, ownConnection bool) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) removeHost(ctx context.Context, name string) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) allowRepository(ctx context.Context, text string, key string) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) setRepositoryCloud(ctx context.Context, address string, allowed bool) (*sidecarGitEnd, error) {
	return self.refused()
}

func (self *sidecarGitHostsSource) removeRepository(ctx context.Context, name string) (*sidecarGitEnd, error) {
	return self.refused()
}
