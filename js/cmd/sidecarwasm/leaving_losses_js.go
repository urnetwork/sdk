//go:build js && wasm && sidecar_page

// What taking this browser out of its network may lose for everyone, beside the storage in it: the keys of shared inboxes
// and of the Team's record, and what was moved into projects, that nobody else is known to have (the core's
// identity_logout_review.go). Every app names each before its sign-out, and so do ur.io's page and the key origin's sheet.
// A removal goes ahead only with the person's yes to each that it finds, which the sheet alone passes on.

package main

import (
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// One of them, with the values of the sdk's SidecarInboxKeysLoss.
type pageLostInbox struct {
	KindId string `json:"kind_id"`
	RepoId string `json:"repo_id"`
	// a project's name where this browser knows it
	Name   string `json:"name"`
	KeysId string `json:"keys_id"`
	Holds  bool   `json:"holds"`
}

type pageLossesView struct {
	LostInboxes []*pageLostInbox `json:"lost_inboxes"`
	// this browser can't tell what it takes along, as before it has been online
	LossesUnread bool `json:"losses_unread"`
}

type pageReviewsLogout interface {
	ReviewLogout() (*sidecar.SidecarLogoutReview, error)
}

func readPageLosses(local pageReviewsLogout) (*pageLossesView, error) {
	view := &pageLossesView{LostInboxes: []*pageLostInbox{}}
	review, err := local.ReviewLogout()
	switch {
	case errors.Is(err, sidecar.ErrSidecarNoIdentity):
		// in no network, so it reads nothing of one
	case errors.Is(err, sidecar.ErrSidecarDevicesPrecondition), errors.Is(err, sidecar.ErrSidecarActNoAuthority):
		view.LossesUnread = true
	case err != nil:
		return nil, err
	default:
		for _, inbox := range review.Inboxes {
			view.LostInboxes = append(view.LostInboxes, &pageLostInbox{
				KindId: inbox.Kind(), RepoId: inbox.RepoId.String(), Name: inbox.Name, KeysId: inbox.Keys, Holds: inbox.Holds(),
			})
		}
	}
	return view, nil
}

func init() {
	pageLosesBeyond = func(signsOut pageSignsOut, agreed []pageLossAgreed) (any, error) {
		reviews, ok := signsOut.(pageReviewsLogout)
		if !ok {
			return nil, nil
		}
		view, err := readPageLosses(reviews)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(view.LostInboxes, func(lost *pageLostInbox) bool {
			return !slices.Contains(agreed, pageLossAgreed{RepoId: lost.RepoId, KeysId: lost.KeysId})
		}) {
			return view.LostInboxes, nil
		}
		return nil, nil
	}
}
