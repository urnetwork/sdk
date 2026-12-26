//go:build !ios_extension && !js

package sdk

// sidecar_mail_unchecked_remote.go -- what removed devices had deleted, where ur daemon
// holds the vault (sidecar_mail_unchecked.go). ur asks the person for the computer's
// unlock itself before it deletes anything, and for nothing else here.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as the root's mail_secret_wire.go names them.
const (
	sidecarControlMethodMailUnchecked       = "mail.unchecked"
	sidecarControlMethodMailUncheckedAnswer = "mail.unchecked.answer"
)

type sidecarControlMailUncheckedParams struct {
	sidecarControlMailScope
}

type sidecarControlMailUncheckedAnswerParams struct {
	sidecarControlMailScope
	SidecarId sidecar.Id                  `json:"removed_sidecar_id"`
	Review    string                      `json:"review"`
	Answer    sidecar.MailUncheckedAnswer `json:"answer"`
}

type sidecarControlMailUncheckedReply struct {
	Reviews  []*sidecar.MailUncheckedReview `json:"reviews,omitempty"`
	Answered *sidecar.MailUncheckedAnswered `json:"answered,omitempty"`
	sidecarControlUnlockRefusal
}

// The vault that ur daemon holds, for the person signed in to the app.
type sidecarMailRemoteUnchecked struct {
	backend *sidecarMailRemoteBackend
	person  sidecarViewPerson
}

// What answers for removed devices behind mail.
func (self *sidecarMailOwnerSource) unchecked(mail *SidecarMail) (sidecarMailUncheckedBackend, error) {
	switch backend := mail.backend.(type) {
	case *sidecarMailRemoteBackend:
		_, person, _ := self.daemonVault(mail)
		return &sidecarMailRemoteUnchecked{backend: backend, person: person}, nil
	case sidecarMailUncheckedBackend:
		return backend, nil
	}
	return nil, errSidecarMailUnavailable
}

// See sidecarMailUncheckedBackend.
func (self *sidecarMailRemoteUnchecked) uncheckedDeletions(ctx context.Context) ([]*sidecar.MailUncheckedReview, error) {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailUncheckedReply{}
	params := &sidecarControlMailUncheckedParams{sidecarControlMailScope: *scope}
	if err := self.backend.remote.call(ctx, sidecarControlMethodMailUnchecked, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list what removed devices had deleted through its daemon")
	}
	return reply.Reviews, nil
}

// See sidecarMailUncheckedBackend. A delete waits for the person at ur's own prompt.
func (self *sidecarMailRemoteUnchecked) answerUnchecked(ctx context.Context, sidecarId sidecar.Id, answer sidecar.MailUncheckedAnswer, review string) (*sidecar.MailUncheckedAnswered, error) {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailUncheckedReply{}
	params := &sidecarControlMailUncheckedAnswerParams{sidecarControlMailScope: *scope, SidecarId: sidecarId, Review: review, Answer: answer}
	if err := self.backend.askPersonWithin(ctx, sidecarMailLoginEndTimeout, sidecarControlMethodMailUncheckedAnswer, params, reply); err != nil {
		var refusal *sidecarControlError
		if !errors.As(err, &refusal) && !errors.Is(err, errSidecarRemoteOffline) {
			// no answer came, and the act may go on
			return nil, errors.Join(errSidecarMailReadEmpty, err)
		}
		return nil, sidecarMailRemoteErr(err, "answer about what a removed device had deleted through its daemon")
	}
	if reply.Refused != "" {
		return nil, self.backend.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	}
	return reply.Answered, nil
}
