//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_git_source.go -- the member's git outside URnetwork from their core,
// or from the daemon that has it (sidecar's git_host_view.go). Each change is
// passed on as the person's own act, and answers with the page as it stands
// after it.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

type sidecarGitHostsSource struct {
	owner *Sidecar
}

// The one way to both backends: act in this process, or the daemon's method with
// its params.
func (self *sidecarGitHostsSource) call(ctx context.Context, method string, confirmed bool, act func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error, paramsOf func(network string) any) (*sidecar.DaemonGitHostsReply, error) {
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		reply := &sidecar.DaemonGitHostsReply{}
		setup, err := core.GitHostSetup()
		if err == nil {
			err = act(setup, reply)
		}
		if refusal := sidecar.GitHostRefusalOf(err); refusal != nil {
			return &sidecar.DaemonGitHostsReply{Refusal: refusal}, nil
		}
		if err != nil {
			return nil, err
		}
		if confirmed && reply.View == nil {
			// what was done is done, whether or not the view reads after it
			if view, err := setup.View(ctx); err == nil {
				reply.View = view
			}
		}
		return reply, nil
	case remote != nil:
		return sidecarDaemonCall[sidecar.DaemonGitHostsReply](ctx, remote, method, confirmed, paramsOf)
	}
	return nil, errSidecarViewUnavailable
}

// The Sidecar's events, as the page hears those that change its git.
type sidecarGitHears func()

func (self sidecarGitHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventGitHosts) {
		self()
	}
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) follow(changed func()) Sub {
	return self.owner.AddEventListener(sidecarGitHears(changed))
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) git(ctx context.Context) (*sidecarGitReading, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodGitHostsShow, false, func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) (err error) {
		reply.View, err = setup.View(ctx)
		return err
	}, func(network string) any {
		return &sidecar.DaemonGitHostsParams{Network: network}
	})
	switch {
	case sidecarGitMissing(err):
		return nil, errSidecarViewUpdateRequired()
	case err != nil:
		return nil, err
	case reply.Refusal != nil:
		return nil, sidecarGitReadError(reply.Refusal)
	case reply.View == nil:
		return nil, &sidecarReadError{}
	}
	return sidecarGitReadingOf(reply.View), nil
}

// A change, as its end. text is what the person typed for a host or a
// repository, "" for neither.
func (self *sidecarGitHostsSource) change(ctx context.Context, method string, confirmed bool, text string, act func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error, paramsOf func(network string) any) (*sidecarGitEnd, error) {
	end := &sidecarGitEnd{}
	if text != "" {
		end.repositoryName, end.hostName = sidecarGitNamed(text)
	}
	reply, err := self.call(ctx, method, confirmed, act, paramsOf)
	switch {
	case errors.Is(err, errSidecarViewUnavailable), sidecarGitMissing(err):
		end.refusalId = SidecarGitRefusedUnavailable
		return end, nil
	case sidecarSaveKeyReason(err) != "":
		end.refusalId = sidecarSaveKeyReason(err)
		return end, nil
	case err != nil:
		return nil, err
	case reply.Refusal != nil:
		end.refusalId = sidecarGitRefusalOf(reply.Refusal)
		return end, nil
	}
	if reply.View != nil {
		end.reading = sidecarGitReadingOf(reply.View)
	}
	if reply.Key != nil {
		end.key = reply.Key.KeyId.String()
	}
	if check := reply.Check; check != nil {
		end.check = &sidecarGitCheck{stateId: string(check.State), shown: sidecarGitFingerprintOf(check.Shown)}
	}
	return end, nil
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) setPerson(ctx context.Context, person *SidecarGitPerson) (*sidecarGitEnd, error) {
	return self.change(ctx, sidecar.DaemonMethodGitHostsNameSet, true, "", func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.SetPerson(ctx, true, &sidecar.GitPerson{Name: person.Name, Email: person.Email})
	}, func(network string) any {
		return &sidecar.DaemonGitHostsNameParams{Network: network, Name: person.Name, Email: person.Email}
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) saveKey(ctx context.Context, replacesKey string, name string, private []byte, passphrase []byte) (*sidecarGitEnd, error) {
	args := &sidecar.GitHostKeySaveArgs{Confirmed: true, Name: name, Private: private, Passphrase: passphrase}
	params := &sidecar.DaemonGitHostsKeySaveParams{Name: name, Private: private, Passphrase: passphrase}
	if replacesKey != "" {
		keyId, err := sidecar.ParseId(replacesKey)
		if err != nil {
			return &sidecarGitEnd{refusalId: SidecarGitRefusedNotFound}, nil
		}
		args.KeyId, params.Replaces = keyId, &keyId
	}
	return self.change(ctx, sidecar.DaemonMethodGitHostsKeySave, true, "", func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		entry, err := setup.SaveKey(ctx, args)
		if err != nil {
			return err
		}
		reply.Key = &sidecar.GitHostKeyView{KeyId: entry.KeyId}
		return nil
	}, func(network string) any {
		params.Network = network
		return params
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) removeKey(ctx context.Context, key string) (*sidecarGitEnd, error) {
	keyId, err := sidecar.ParseId(key)
	if err != nil {
		return &sidecarGitEnd{refusalId: SidecarGitRefusedNotFound}, nil
	}
	return self.change(ctx, sidecar.DaemonMethodGitHostsKeyRemove, true, "", func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.RemoveKey(ctx, true, keyId)
	}, func(network string) any {
		return &sidecar.DaemonGitHostsKeyRemoveParams{Network: network, KeyId: keyId}
	})
}

// See sidecarGitSource. It changes nothing, and is the person's act where the
// host then sees this device.
func (self *sidecarGitHostsSource) checkHost(ctx context.Context, text string, ownConnection bool) (*sidecarGitEnd, error) {
	return self.change(ctx, sidecar.DaemonMethodGitHostsHostCheck, ownConnection, text, func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) (err error) {
		reply.Check, err = setup.CheckHost(ctx, ownConnection, text, ownConnection)
		return err
	}, func(network string) any {
		return &sidecar.DaemonGitHostsHostParams{Network: network, Host: text, OwnConnection: ownConnection}
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) confirmHost(ctx context.Context, text string, shown *SidecarGitFingerprint, ownConnection bool) (*sidecarGitEnd, error) {
	pin := sidecar.GitHostKeyPin{Type: shown.kind, Fingerprint: shown.Text}
	return self.change(ctx, sidecar.DaemonMethodGitHostsHostConfirm, true, text, func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.ConfirmNamedHost(ctx, true, text, pin, ownConnection)
	}, func(network string) any {
		return &sidecar.DaemonGitHostsHostParams{Network: network, Host: text, Pin: &pin, OwnConnection: ownConnection}
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) removeHost(ctx context.Context, name string) (*sidecarGitEnd, error) {
	return self.change(ctx, sidecar.DaemonMethodGitHostsHostRemove, true, "", func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.RemoveNamedHost(ctx, true, name)
	}, func(network string) any {
		return &sidecar.DaemonGitHostsHostParams{Network: network, Host: name}
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) allowRepository(ctx context.Context, text string, key string) (*sidecarGitEnd, error) {
	params := &sidecar.DaemonGitHostsRepositoryParams{Address: text}
	keyId := sidecar.Id{}
	if key != "" {
		var err error
		if keyId, err = sidecar.ParseId(key); err != nil {
			return &sidecarGitEnd{refusalId: SidecarGitRefusedNotFound}, nil
		}
		params.KeyId = &keyId
	}
	return self.change(ctx, sidecar.DaemonMethodGitHostsRepositoryAllow, true, text, func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.AllowAddress(ctx, true, text, keyId, nil)
	}, func(network string) any {
		params.Network = network
		return params
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) setRepositoryCloud(ctx context.Context, address string, allowed bool) (*sidecarGitEnd, error) {
	return self.change(ctx, sidecar.DaemonMethodGitHostsRepositoryAllow, true, address, func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.AllowAddress(ctx, true, address, sidecar.Id{}, &allowed)
	}, func(network string) any {
		return &sidecar.DaemonGitHostsRepositoryParams{Network: network, Address: address, CloudComputers: &allowed}
	})
}

// See sidecarGitSource.
func (self *sidecarGitHostsSource) removeRepository(ctx context.Context, name string) (*sidecarGitEnd, error) {
	return self.change(ctx, sidecar.DaemonMethodGitHostsRepositoryRemove, true, "", func(setup *sidecar.GitHostSetup, reply *sidecar.DaemonGitHostsReply) error {
		return setup.RemoveRepository(ctx, true, name)
	}, func(network string) any {
		return &sidecar.DaemonGitHostsRepositoryParams{Network: network, Repository: name}
	})
}

// The repository and the host that the person's text names, as the core names
// them, each "" where it names none. The core reads the text itself for what it
// does: this is for the page's words.
func sidecarGitNamed(text string) (repositoryName string, hostName string) {
	hosts, settings := sidecar.DefaultGitHosts(), sidecar.DefaultGitHostSettings()
	text = strings.TrimSpace(text)
	if address, err := sidecar.ParseGitHostAddress(text, hosts, settings); err == nil {
		return address.Name(), address.HostName()
	}
	// a host alone, whose address needs some path
	if address, err := sidecar.ParseGitHostAddress("ssh://"+text+"/host", hosts, settings); err == nil && !strings.Contains(text, "/") {
		return "", address.HostName()
	}
	return "", ""
}

// The refusals the page has words for. A newer daemon may have others.
var sidecarGitRefusalIds = []string{
	SidecarGitRefusedAddress, SidecarGitRefusedAddressNotSsh, SidecarGitRefusedCantRead, SidecarGitRefusedDevice,
	SidecarGitRefusedHostChanged, SidecarGitRefusedHostKnown, SidecarGitRefusedHostUnknown, SidecarGitRefusedKeyNotPrivate,
	SidecarGitRefusedKeyPassphrase, SidecarGitRefusedKeyPublic, SidecarGitRefusedKeyWeak, SidecarGitRefusedMaxCount,
	SidecarGitRefusedName, SidecarGitRefusedNetwork, SidecarGitRefusedNoKey, SidecarGitRefusedNotEnrolled,
	SidecarGitRefusedNotFound, SidecarGitRefusedOff, SidecarGitRefusedOwnConnection, SidecarGitRefusedOwnNever, SidecarGitRefusedOwnOff,
	SidecarGitRefusedOwnUnneeded, SidecarGitRefusedPolicyUnread, SidecarGitRefusedUnavailable, SidecarGitRefusedUnreachable,
	SidecarGitRefusedWhichKey, SidecarGitRefusedWrongPassphrase,
}

func sidecarGitRefusalOf(refusal *sidecar.GitHostRefusal) string {
	if slices.Contains(sidecarGitRefusalIds, refusal.Code) {
		return refusal.Code
	}
	return SidecarGitRefusedFailed
}

// Why a read was refused, as its page shows it.
func sidecarGitReadError(refusal *sidecar.GitHostRefusal) error {
	switch refusalId := sidecarGitRefusalOf(refusal); refusalId {
	case SidecarGitRefusedNotEnrolled, SidecarGitRefusedUnavailable, SidecarGitRefusedDevice:
		return &sidecarReadError{state: SidecarReadUnavailable, id: refusalId}
	case SidecarGitRefusedUnreachable:
		return &sidecarReadError{offline: true, id: refusalId}
	default:
		return &sidecarReadError{id: refusalId}
	}
}

// The kinds of keys as their hosts' pages write them.
var sidecarGitTypeNames = map[string]string{
	"ssh-ed25519":         "Ed25519",
	"ssh-rsa":             "RSA",
	"ecdsa-sha2-nistp256": "ECDSA",
	"ecdsa-sha2-nistp384": "ECDSA",
	"ecdsa-sha2-nistp521": "ECDSA",
}

func sidecarGitFingerprintNamed(kind string, text string) *SidecarGitFingerprint {
	typeName := sidecarGitTypeNames[kind]
	if typeName == "" {
		typeName = sidecarShownName(kind)
	}
	return &SidecarGitFingerprint{TypeName: typeName, Text: sidecarShownName(text), kind: kind}
}

// nil for nil.
func sidecarGitFingerprintOf(pin *sidecar.GitHostKeyPin) *SidecarGitFingerprint {
	if pin == nil {
		return nil
	}
	return sidecarGitFingerprintNamed(pin.Type, pin.Fingerprint)
}

func sidecarGitNames(names []string) *StringList {
	list := NewStringList()
	for _, name := range names {
		list.Add(sidecarShownName(name))
	}
	return list
}

func sidecarGitPersonOf(person *sidecar.GitPerson) *SidecarGitPerson {
	if person == nil {
		return nil
	}
	return &SidecarGitPerson{Name: sidecarShownName(person.Name), Email: sidecarShownName(person.Email)}
}

func sidecarGitReadingOf(view *sidecar.GitHostSetupView) *sidecarGitReading {
	reading := &sidecarGitReading{
		canChange:    view.CanChange,
		person:       sidecarGitPersonOf(view.Person),
		suggested:    sidecarGitPersonOf(view.Suggested),
		personWanted: view.PersonWanted,
		unreadCount:  max(0, view.UnreadCount-len(view.UnreadKeyIds)),
	}
	if view.Off != nil {
		reading.offId = sidecarGitRefusalOf(view.Off)
	}
	keyHostNames := map[sidecar.Id][]string{}
	repositories := slices.DeleteFunc(slices.Clone(view.Repositories), func(repository *sidecar.GitHostRepositoryView) bool {
		return repository == nil
	})
	for _, repository := range repositories {
		if !slices.Contains(keyHostNames[repository.KeyId], repository.Host) {
			keyHostNames[repository.KeyId] = append(keyHostNames[repository.KeyId], repository.Host)
		}
	}
	for _, key := range view.Keys {
		if key == nil {
			continue
		}
		former := NewStringList()
		for _, device := range key.FormerDevices {
			former.Add(sidecarShownName(device.Name))
		}
		reading.keys = append(reading.keys, &SidecarGitKey{
			Key:               key.KeyId.String(),
			Name:              sidecarShownName(key.Name),
			PublicLine:        sidecarShownName(key.Public),
			Fingerprint:       sidecarGitFingerprintNamed(key.Type, key.Fingerprint),
			Brought:           key.Brought,
			SavedAtMillis:     key.SavedMs,
			Here:              key.Here,
			FormerDeviceNames: former,
			RepositoryNames:   sidecarGitNames(key.Repositories),
			HostNames:         sidecarGitNames(keyHostNames[key.KeyId]),
		})
	}
	for _, keyId := range view.UnreadKeyIds {
		reading.keys = append(reading.keys, &SidecarGitKey{
			Key:               keyId.String(),
			Unread:            true,
			FormerDeviceNames: NewStringList(),
			RepositoryNames:   NewStringList(),
			HostNames:         NewStringList(),
		})
	}
	for _, host := range view.Hosts {
		if host == nil {
			continue
		}
		fingerprints := NewSidecarGitFingerprintList()
		for _, pin := range host.Pins {
			fingerprints.Add(sidecarGitFingerprintOf(&pin))
		}
		reading.hosts = append(reading.hosts, &SidecarGitHost{
			Name:               sidecarShownName(host.Host),
			Known:              host.Known,
			KeysPageUrl:        host.KeysPage,
			Fingerprints:       fingerprints,
			ConfirmedAtMillis:  host.ConfirmedMs,
			NeedsOwnConnection: host.NeedsOwnConnection,
			OwnConnection:      host.OwnConnection,
			RepositoryNames:    sidecarGitNames(host.Repositories),
		})
	}
	for _, repository := range repositories {
		row := &SidecarGitRepository{
			Name:            sidecarShownName(repository.Repository),
			Address:         sidecarShownName(repository.Address),
			HostName:        sidecarShownName(repository.Host),
			KeyKey:          repository.KeyId.String(),
			AllowedAtMillis: repository.AllowedMs,
			CloudComputers:  repository.CloudComputers,
		}
		key, host := reading.key(row.KeyKey), reading.host(row.HostName)
		if key != nil {
			row.KeyName = key.Name
		}
		switch {
		case host == nil:
			row.BlockedId = SidecarGitRefusedHostUnknown
		case host.NeedsOwnConnection && sidecarGitOwnNever:
			row.BlockedId = SidecarGitRefusedOwnNever
		case host.NeedsOwnConnection && !host.OwnConnection:
			row.BlockedId = SidecarGitRefusedOwnConnection
		case key == nil:
			row.BlockedId = SidecarGitRefusedNoKey
		case key.Unread:
			row.BlockedId = SidecarGitRefusedCantRead
		case !key.Here:
			row.BlockedId = SidecarGitRefusedKeyWaiting
		}
		reading.repositories = append(reading.repositories, row)
	}
	return reading
}
