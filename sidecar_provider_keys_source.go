//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_provider_keys_source.go -- the page of the person's provider keys over
// the core in this process, or over the daemon that owns it by the same shapes
// (DESIGN-THIRD-PASS §56.4). No error of it has a word of a provider's: that is
// in an answer, as ProviderText.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods for provider keys, as the core names them on the
// computers that have a daemon (provider_key_daemon.go), and their params.
const (
	sidecarControlMethodProviderKeyList    = "provider_key.list"
	sidecarControlMethodProviderKeyUsage   = "provider_key.usage"
	sidecarControlMethodProviderKeyText    = "provider_key.text"
	sidecarControlMethodProviderKeyCheck   = "provider_key.check"
	sidecarControlMethodProviderKeyConnect = "provider_key.connect"
	sidecarControlMethodProviderKeyChoose  = "provider_key.choose"
	sidecarControlMethodProviderKeyAnswer  = "provider_key.answer"
	sidecarControlMethodProviderKeyKeep    = "provider_key.keep"
	sidecarControlMethodProviderKeyRecheck = "provider_key.recheck"
	sidecarControlMethodProviderKeyGateway = "provider_key.gateway"
	sidecarControlMethodProviderKeyRemove  = "provider_key.remove"
)

type sidecarProviderKeyListParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarProviderKeyTextParams struct {
	Network  string `json:"network,omitempty"`
	Provider string `json:"provider"`
	Locale   string `json:"locale,omitempty"`
}

type sidecarProviderKeyDraftParams struct {
	Network string `json:"network,omitempty"`
	sidecar.ProviderKeyDraft
}

type sidecarProviderKeyChooseParams struct {
	Network string                     `json:"network,omitempty"`
	Slug    string                     `json:"slug"`
	Choice  *sidecar.ProviderKeyChoice `json:"choice"`
}

type sidecarProviderKeyAnswerParams struct {
	Network string `json:"network,omitempty"`
	Slug    string `json:"slug"`
	SavedMs int64  `json:"saved_ms"`
	Keep    bool   `json:"keep"`
}

type sidecarProviderKeyKeepParams struct {
	Network    string       `json:"network,omitempty"`
	Slug       string       `json:"slug"`
	SidecarIds []sidecar.Id `json:"sidecar_ids"`
}

type sidecarProviderKeySlugParams struct {
	Network string `json:"network,omitempty"`
	Slug    string `json:"slug"`
}

type sidecarProviderKeyGatewayParams struct {
	Network string `json:"network,omitempty"`
	Slug    string `json:"slug"`
	Harness string `json:"harness"`
	On      bool   `json:"on"`
	Warning string `json:"warning,omitempty"`
}

// Turns a program of this computer on, for a warning that was shown, or off;
// nil on a device that has no gateway.
var sidecarProviderKeyAllow func(ctx context.Context, core *sidecar.Sidecar, slug string, harness string, warning string) error

// Bound to the network the Sidecar was enrolled in when the page opened.
type sidecarProviderKeysCoreSource struct {
	*sidecarNetworkMember
}

func newSidecarProviderKeysSource(owner *Sidecar, api *Api) sidecarProviderKeysSource {
	return &sidecarProviderKeysCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api)}
}

// One read or act, by the core of this process or the daemon.
func sidecarProviderKeyCall[T any](
	ctx context.Context,
	source *sidecarProviderKeysCoreSource,
	here func(core *sidecar.Sidecar) (*T, error),
	method string,
	confirmed bool,
	paramsOf func(network string) any,
) (*T, error) {
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case source.core != nil:
		return here(source.core)
	case source.remote != nil:
		return sidecarDaemonCall[T](ctx, source.remote, method, confirmed, paramsOf)
	}
	return nil, errSidecarModelsNoCore
}

func (self *sidecarProviderKeysCoreSource) keys(ctx context.Context) (*sidecarProviderKeys, error) {
	views, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*[]*sidecar.ProviderKeyView, error) {
		views, err := core.ProviderKeyViews(ctx)
		return &views, err
	}, sidecarControlMethodProviderKeyList, false, func(network string) any {
		return &sidecarProviderKeyListParams{Network: network}
	})
	if err != nil {
		return nil, sidecarProviderKeysReadError(err)
	}
	keys := &sidecarProviderKeys{keys: []*sidecar.ProviderKeyView{}, deviceNames: map[string]string{}}
	names := map[string]string{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		if devices := approvals.GetDevices(); devices != nil {
			for i := range devices.Len() {
				device := devices.Get(i)
				names[device.SidecarId.IdStr] = sidecarShownText(device.Name)
			}
		}
	}
	for _, view := range *views {
		if view == nil || view.Slug == "" {
			return nil, errSidecarProviderKeys
		}
		keys.keys = append(keys.keys, view)
		for _, app := range view.Apps {
			// those that are shown, so that another device's change tells nothing
			if name := names[app.SidecarId.String()]; !app.Here && name != "" {
				keys.deviceNames[app.SidecarId.String()] = name
			}
		}
	}
	return keys, nil
}

var errSidecarProviderKeys = errors.New("provider keys: the answer does not hold together")

func (self *sidecarProviderKeysCoreSource) terms(ctx context.Context, provider string) (*sidecar.ComputeDisclosureView, error) {
	locale := self.owner.disclosureMemoryOf().localeNow()
	terms, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ComputeDisclosureView, error) {
		return core.ProviderKeyText(ctx, provider, locale)
	}, sidecarControlMethodProviderKeyText, false, func(network string) any {
		return &sidecarProviderKeyTextParams{Network: network, Provider: provider, Locale: locale}
	})
	if err == nil && (terms.Id == "" || terms.Version == 0 || terms.Summary == "") {
		// a yes to nothing would stand for a text nobody saw
		err = errSidecarProviderKeys
	}
	return terms, sidecarProviderKeyActError(err)
}

func (self *sidecarProviderKeysCoreSource) acknowledge(ctx context.Context, terms *sidecar.ComputeDisclosureView) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return sidecarProviderKeyActError(self.owner.AckDisclosureShown(terms.Id, int64(terms.Version), int64(terms.Revision), terms.Locale))
}

func (self *sidecarProviderKeysCoreSource) check(ctx context.Context, draft *sidecar.ProviderKeyDraft) (*sidecar.ProviderKeyCheckView, error) {
	answer, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyCheckView, error) {
		return core.CheckProviderKey(ctx, draft, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeyCheck, true, func(network string) any {
		return &sidecarProviderKeyDraftParams{Network: network, ProviderKeyDraft: *draft}
	})
	return answer, sidecarProviderKeyDraftError(err)
}

func (self *sidecarProviderKeysCoreSource) connect(ctx context.Context, draft *sidecar.ProviderKeyDraft) (*sidecar.ProviderKeyConnected, error) {
	answer, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyConnected, error) {
		return core.ConnectProviderKey(ctx, draft, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeyConnect, true, func(network string) any {
		return &sidecarProviderKeyDraftParams{Network: network, ProviderKeyDraft: *draft}
	})
	return answer, sidecarProviderKeyDraftError(err)
}

func (self *sidecarProviderKeysCoreSource) choose(ctx context.Context, slug string, choice *sidecar.ProviderKeyChoice) error {
	_, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyView, error) {
		return core.ChooseProviderKey(ctx, slug, choice, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeyChoose, true, func(network string) any {
		return &sidecarProviderKeyChooseParams{Network: network, Slug: slug, Choice: choice}
	})
	return sidecarProviderKeyActError(err)
}

func (self *sidecarProviderKeysCoreSource) recheck(ctx context.Context, slug string) (*sidecar.ProviderKeyCheckView, error) {
	answer, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyCheckView, error) {
		return core.RecheckProviderKey(ctx, slug)
	}, sidecarControlMethodProviderKeyRecheck, false, func(network string) any {
		return &sidecarProviderKeySlugParams{Network: network, Slug: slug}
	})
	return answer, sidecarProviderKeyActError(err)
}

func (self *sidecarProviderKeysCoreSource) answer(ctx context.Context, slug string, savedMillis int64, keep bool) error {
	_, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyView, error) {
		return core.AnswerProviderKey(ctx, slug, savedMillis, keep, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeyAnswer, true, func(network string) any {
		return &sidecarProviderKeyAnswerParams{Network: network, Slug: slug, SavedMs: savedMillis, Keep: keep}
	})
	return sidecarProviderKeyActError(err)
}

func (self *sidecarProviderKeysCoreSource) keep(ctx context.Context, slug string, sidecarIds []sidecar.Id) error {
	_, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyView, error) {
		return core.KeepProviderKey(ctx, slug, sidecarIds, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeyKeep, true, func(network string) any {
		return &sidecarProviderKeyKeepParams{Network: network, Slug: slug, SidecarIds: sidecarIds}
	})
	return sidecarProviderKeyActError(err)
}

func (self *sidecarProviderKeysCoreSource) allow(ctx context.Context, slug string, harness string, warning string) error {
	_, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*struct{}, error) {
		if sidecarProviderKeyAllow == nil {
			return nil, &sidecarProviderKeyError{id: SidecarProviderKeyErrorFailed}
		}
		return nil, sidecarProviderKeyAllow(ctx, core, slug, harness, warning)
	}, sidecarControlMethodProviderKeyGateway, true, func(network string) any {
		return &sidecarProviderKeyGatewayParams{Network: network, Slug: slug, Harness: harness, On: warning != "", Warning: warning}
	})
	return sidecarProviderKeyActError(err)
}

func (self *sidecarProviderKeysCoreSource) remove(ctx context.Context, slug string) error {
	_, err := sidecarProviderKeyCall(ctx, self, func(core *sidecar.Sidecar) (*struct{}, error) {
		return nil, core.RemoveProviderKey(ctx, slug, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeyRemove, true, func(network string) any {
		return &sidecarProviderKeySlugParams{Network: network, Slug: slug}
	})
	return sidecarProviderKeyActError(err)
}

// The errors of the core that are told apart, whether they come as they are or
// as a daemon's words, which begin with theirs.
var sidecarProviderKeyErrors = []struct {
	err error
	id  string
}{
	{err: sidecar.ErrProviderKeyNotFound, id: SidecarProviderKeyErrorChanged},
	{err: sidecar.ErrDisclosureChanged, id: SidecarProviderKeyErrorChanged},
	{err: sidecar.ErrProviderKeyDevice, id: SidecarProviderKeyErrorNotAllowed},
	{err: sidecar.ErrProviderKeyMaxCount, id: SidecarProviderKeyErrorTooMany},
	{err: sidecar.ErrProviderKeyWaitingForDevice, id: SidecarProviderKeyErrorWaiting},
	{err: sidecar.ErrProviderKeyTypeAgain, id: SidecarProviderKeyErrorChanged},
	{err: sidecar.ErrProviderKeyOff, id: SidecarProviderKeyErrorOff},
	{err: sidecar.ErrProviderKeyNoLimit, id: SidecarProviderKeyErrorNeedsLimit},
	{err: sidecar.ErrProviderKeyUnreachable, id: SidecarProviderKeyErrorUnreachable},
}

func sidecarProviderKeyIs(err error, told error) bool {
	if errors.Is(err, told) {
		return true
	}
	var control *sidecarControlError
	return errors.As(err, &control) && strings.HasPrefix(control.Message, told.Error())
}

// What an error of an act tells the person, nil for none.
func sidecarProviderKeyActError(err error) error {
	if err == nil {
		return nil
	}
	for _, told := range sidecarProviderKeyErrors {
		if sidecarProviderKeyIs(err, told.err) {
			return &sidecarProviderKeyError{id: told.id}
		}
	}
	var address *sidecar.ProviderKeyAddressError
	if errors.As(err, &address) {
		return &sidecarProviderKeyError{id: string(address.Code)}
	}
	if sidecarProviderKeyIs(err, sidecar.ErrProviderKeyAddress) {
		code, _, _ := strings.Cut(strings.TrimPrefix(err.Error(), sidecar.ErrProviderKeyAddress.Error()+": "), ":")
		if sidecarProviderKeyAddressErrors[code] {
			return &sidecarProviderKeyError{id: code}
		}
	}
	var disclosure *sidecar.DisclosureRequiredError
	if errors.As(err, &disclosure) {
		return &sidecarProviderKeyError{id: SidecarProviderKeyErrorChanged}
	}
	return err
}

// The same of a typed key, whose own form is then what is wrong with it.
func sidecarProviderKeyDraftError(err error) error {
	if err != nil && sidecarProviderKeyIs(err, sidecar.ErrProviderKeyInvalid) {
		return &sidecarProviderKeyError{id: SidecarProviderKeyErrorKeyForm}
	}
	return sidecarProviderKeyActError(err)
}

// What an error of a read shows.
func sidecarProviderKeysReadError(err error) error {
	switch {
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	case errors.Is(err, errSidecarModelsNoCore):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case sidecarProviderKeyIs(err, sidecar.ErrProviderKeyDevice):
		// a tagged, delegated or suspended device is no person's
		return &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return err
}

func (self *sidecarProviderKeysCoreSource) listen(changed func()) Sub {
	return self.owner.AddEventListener(sidecarProviderKeysListening(changed))
}

type sidecarProviderKeysListening func()

func (self sidecarProviderKeysListening) SidecarEventReceived(event *SidecarEvent) {
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventComputePolicyChanged:
		// a provider that is off now, or other rules of the network
		self()
	}
}
