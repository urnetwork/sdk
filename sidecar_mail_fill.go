//go:build !ios_extension && (!js || sidecar_page)

// Burner's Android provider (AN-8, QD-1705). Each call runs inside its OS-requested foreground grant. Only the
// in-process backend is eligible. A paired device delegates through the core's consented receiver, never the
// general-purpose daemon or an app cache. Nothing here logs a site, an account, a code or a credential.

package sdk

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/urnetwork/sidecar"
)

// A separate capability from the whole-vault API, so a fill never falls back to an unscoped read.
type sidecarMailFillBackend interface {
	fillReadContext(ctx context.Context) (context.Context, context.CancelFunc, func() error, error)
	fillLogins(ctx context.Context, query *sidecar.MailFillQuery) (*sidecar.MailFillLogins, error)
	fillCredential(ctx context.Context, selection *sidecar.MailFillSelection) (*sidecar.MailFillCredential, error)
}

// Only a successful selection carries any secret. An error is its stable code alone.
type sidecarMailFillReply struct {
	Ok         bool                       `json:"ok"`
	Code       string                     `json:"code,omitempty"`
	Categories *sidecarMailFillCategories `json:"categories,omitempty"`
	Accounts   *sidecar.MailFillLogins    `json:"accounts,omitempty"`
	Credential *sidecarMailFillValue      `json:"credential,omitempty"`
}

// A password and its username, or a time-limited TOTP value without the seed or any other account data.
type sidecarMailFillValue struct {
	EntryId     sidecar.Id `json:"entry_id"`
	Origin      string     `json:"origin"`
	Username    string     `json:"username,omitempty"`
	Password    string     `json:"password,omitempty"`
	OneTimeCode string     `json:"one_time_code,omitempty"`
	UntilMs     int64      `json:"until_ms,omitempty"`
}

// Open a scoped read, construct the answer, then revalidate the same grant just before release. The caller's
// cancellation and a grant ending during serialization both discard a result.
func (self *SidecarMailBook) fillRead(action func(context.Context, sidecarMailFillBackend) (*sidecarMailFillReply, error)) (string, error) {
	refuse := func(err error) (string, error) {
		return sidecarMailBookJson(&sidecarMailFillReply{Code: sidecarMailCodeOf(err)})
	}
	ctx, cancel, err := self.callCtx()
	if err != nil {
		return refuse(err)
	}
	defer cancel()
	backend, ok := self.mail.backend.(sidecarMailFillBackend)
	if !ok || backend == nil {
		return refuse(errSidecarMailUnavailable)
	}
	ctx, finish, check, err := backend.fillReadContext(ctx)
	if err != nil {
		return refuse(err)
	}
	defer finish()
	answer, err := action(ctx, backend)
	if err != nil {
		return refuse(err)
	}
	encoded, err := sidecarMailBookJson(answer)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return refuse(err)
	}
	if err := check(); err != nil {
		return refuse(err)
	}
	return encoded, nil
}

// Return one page of account labels for one HTTPS origin, one relying party or the person's native-app chooser.
// The chooser receives no passwords, private keys, URL paths, code seeds or codes. query holds the words a person typed,
// and cursor is the answer's own, which asks for the page after it; a page with more after it can hold no login.
func (self *SidecarMailBook) FillLogins(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		query := &sidecar.MailFillQuery{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, query) != nil || query.Max <= 0 {
			return "", errSidecarMailBookRequest
		}
		return self.fillRead(func(ctx context.Context, backend sidecarMailFillBackend) (*sidecarMailFillReply, error) {
			logins, err := backend.fillLogins(ctx, query)
			if err != nil {
				return nil, err
			}
			if logins == nil || logins.Logins == nil {
				return nil, sidecar.ErrMailClientInvalid
			}
			return &sidecarMailFillReply{Ok: true, Accounts: logins}, nil
		})
	})
}

// Read the selected entry's password or current code after the provider verified the requesting application.
func (self *SidecarMailBook) FillCredential(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		selected := &sidecar.MailFillSelection{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, selected) != nil || selected.EntryId == (sidecar.Id{}) || selected.Origin == "" {
			return "", errSidecarMailBookRequest
		}
		return self.fillRead(func(ctx context.Context, backend sidecarMailFillBackend) (*sidecarMailFillReply, error) {
			credential, err := backend.fillCredential(ctx, selected)
			if err != nil {
				return nil, err
			}
			if credential == nil || credential.EntryId != selected.EntryId || (credential.Code != nil) != selected.Code {
				return nil, sidecar.ErrMailClientInvalid
			}
			value := &sidecarMailFillValue{EntryId: credential.EntryId, Origin: credential.Origin}
			if selected.Code {
				value.OneTimeCode = credential.Code.Code
				value.UntilMs = credential.Code.Until.UnixMilli()
			} else {
				value.Username = credential.Username
				value.Password = credential.Password
			}
			return &sidecarMailFillReply{Ok: true, Credential: value}, nil
		})
	})
}

// Bind the read to the foreground grant active when the provider entered the SDK.
func (self *sidecarMailCoreBackend) fillReadContext(ctx context.Context) (context.Context, context.CancelFunc, func() error, error) {
	if self.client == nil {
		return nil, nil, nil, sidecar.ErrMailUnbound
	}
	return self.client.ForegroundFillReadContext(ctx)
}

// Ask the local client for account summaries.
func (self *sidecarMailCoreBackend) fillLogins(ctx context.Context, query *sidecar.MailFillQuery) (*sidecar.MailFillLogins, error) {
	return self.client.FillLogins(ctx, query)
}

// Ask the local client for a selected credential.
func (self *sidecarMailCoreBackend) fillCredential(ctx context.Context, selected *sidecar.MailFillSelection) (*sidecar.MailFillCredential, error) {
	return self.client.FillCredential(ctx, selected)
}

// Only the current addresses of live categories can host a new site's login. An unavailable receiver is
// identified for the person's Pair and Set up a store indexer actions. No vault entries or people are read.
type sidecarMailFillCategories struct {
	Ready     bool     `json:"ready"`
	Receiver  string   `json:"receiver,omitempty"`
	Addresses []string `json:"addresses"`
	More      bool     `json:"more"`
	// Asks for the page after this one, where there is More.
	Cursor string `json:"cursor,omitempty"`
}

// A category's place in the choices, which are newest first: where a page ended, also once that category is gone.
type sidecarMailFillPlace struct {
	createdMillis int64
	label         string
}

func (self sidecarMailFillPlace) compare(other sidecarMailFillPlace) int {
	return cmp.Or(cmp.Compare(other.createdMillis, self.createdMillis), cmp.Compare(self.label, other.label))
}

func (self sidecarMailFillPlace) cursor() string {
	return strconv.FormatInt(self.createdMillis, 10) + "." + self.label
}

func sidecarMailFillPlaceOf(cursor string) (sidecarMailFillPlace, bool) {
	millis, label, found := strings.Cut(cursor, ".")
	createdMillis, err := strconv.ParseInt(millis, 10, 64)
	return sidecarMailFillPlace{createdMillis: createdMillis, label: label}, found && err == nil && label != ""
}

// Read one page of the category choices for a sign-up, newest first: those whose address holds every word of query,
// after cursor. An offline paired device does not create a substitute local address.
func (self *SidecarMailBook) FillCategories(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Max    int    `json:"max"`
			Query  string `json:"query"`
			Cursor string `json:"cursor"`
		}{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, request) != nil || request.Max <= 0 ||
			len(request.Query) > sidecar.DefaultMailVaultSettings().FillQueryMaxByteCount {
			return "", errSidecarMailBookRequest
		}
		after, ok := sidecarMailFillPlaceOf(request.Cursor)
		if !ok && request.Cursor != "" {
			return "", errSidecarMailBookRequest
		}
		words := strings.Fields(strings.ToLower(request.Query))
		return self.fillRead(func(ctx context.Context, _ sidecarMailFillBackend) (*sidecarMailFillReply, error) {
			place, err := self.mail.mailPlace(ctx)
			if err != nil {
				return nil, err
			}
			categories := &sidecarMailFillCategories{Addresses: []string{}}
			answer := &sidecarMailFillReply{Ok: true, Categories: categories}
			switch place.Mode {
			case SidecarMailPlaceStore:
				categories.Ready = true
			case SidecarMailPlacePaired:
				categories.Ready = place.ReceiverId != nil && place.ReceiverOnline
				categories.Receiver = place.Receiver
			case SidecarMailPlaceElsewhere:
				categories.Receiver = place.Receiver
			default:
				return nil, errSidecarMailUnavailable
			}
			if !categories.Ready {
				return answer, nil
			}
			burners, err := self.mail.backend.burners(ctx)
			if err != nil {
				return nil, err
			}
			aliases, err := self.mail.backend.aliases(ctx)
			if err != nil {
				return nil, err
			}
			placeOf := func(category *sidecarMailBookCategory) sidecarMailFillPlace {
				return sidecarMailFillPlace{createdMillis: category.CreatedMillis, label: category.Label}
			}
			live := sidecarMailBookCategoriesOf(burners, sidecarMailBookZoneOf(aliases))
			slices.SortFunc(live, func(a *sidecarMailBookCategory, b *sidecarMailBookCategory) int {
				return placeOf(a).compare(placeOf(b))
			})
			last := ""
			for _, category := range live {
				address := category.CurrentAddress
				if category.State != "live" || address == "" || request.Cursor != "" && placeOf(category).compare(after) <= 0 ||
					slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(address, word) }) {
					continue
				}
				if len(categories.Addresses) >= request.Max {
					categories.More, categories.Cursor = true, last
					break
				}
				categories.Addresses = append(categories.Addresses, address)
				last = placeOf(category).cursor()
			}
			return answer, nil
		})
	})
}
