//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// The skills and imports of a page, whose core has none and no enclave to import one
// in: unavailable.
type sidecarSkillNoSource struct{}

func newSidecarSkillsSource(owner *Sidecar, api *Api) sidecarSkillsSource {
	return sidecarSkillNoSource{}
}

func newSidecarSkillGetSource(owner *Sidecar, api *Api) sidecarSkillGetSource {
	return sidecarSkillNoSource{}
}

func newSidecarSkillImportSource(owner *Sidecar, api *Api) sidecarSkillImportSource {
	return sidecarSkillNoSource{}
}

func (self sidecarSkillNoSource) none() ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarSkillNoSource) current() bool {
	return true
}

func (self sidecarSkillNoSource) installState(ctx context.Context) (string, error) {
	return SidecarInstallNotYet, nil
}

func (self sidecarSkillNoSource) featured(ctx context.Context) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) installed(ctx context.Context, name string) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) warning(ctx context.Context, name string) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) detect(ctx context.Context, request []byte) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) file(ctx context.Context, path string) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) get(ctx context.Context, request []byte) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) reviewUpdate(ctx context.Context, request []byte) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) reviewRemoval(ctx context.Context, name string) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) update(ctx context.Context, request []byte) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) control(ctx context.Context, request []byte) ([]byte, error) {
	return self.none()
}

func (self sidecarSkillNoSource) remove(ctx context.Context, request []byte) error {
	_, err := self.none()
	return err
}

func (self sidecarSkillNoSource) keep(ctx context.Context, request []byte) error {
	_, err := self.none()
	return err
}

func (self sidecarSkillNoSource) talk(ctx context.Context, request []byte) (string, error) {
	_, err := self.none()
	return "", err
}

func (self sidecarSkillNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}

func (self sidecarSkillNoSource) acknowledge(ctx context.Context, disclosureId string, version int64) error {
	_, err := self.none()
	return err
}
