//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_senders_core.go -- what the Block Wizard and Blocked senders read
// and change of this Sidecar's mail (sidecar_mail_cleanup_view_controller.go,
// sidecar_mail_blocked_view_controller.go), through the same source as the other
// mail screens (sidecar_mail_desk_core.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The Block Wizard (sidecar_mail_cleanup_view_controller.go) for the member
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenMailCleanupViewController(api *Api) *SidecarMailCleanupViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarMailCleanupViewController(self.ctx, source, source, defaultSidecarMailCleanupSettings())
}

// Blocked senders (sidecar_mail_blocked_view_controller.go) for the member signed
// in to api. Close it with the screen.
func (self *Sidecar) OpenMailBlockedViewController(api *Api) *SidecarMailBlockedViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailBlockedViewController(self.ctx, source, desk, defaultSidecarMailBlockedSettings())
}

func sidecarDeskBlockCardOf(card *sidecar.MailBlockCard) *sidecarDeskBlockCard {
	return &sidecarDeskBlockCard{
		key: card.Key, name: card.Name, kind: card.Kind, verified: card.Verified, messageCount: int(card.Messages),
		openedCount: int(card.Opened), subjects: card.Subjects, reasonIds: card.Reasons, unsubscribe: card.Unsubscribe,
		whyId: card.Why, choice: card.Decision,
	}
}

func sidecarDeskBlockBatchOf(reply *sidecar.MailBlockResult) (*sidecarDeskBlockBatch, error) {
	if reply.Batch == nil {
		return nil, errSidecarMailReadEmpty
	}
	batch := &sidecarDeskBlockBatch{
		review: reply.Batch.Review, leftCount: int(reply.Batch.Left), resumed: reply.Batch.Resumed, done: reply.Batch.Done,
	}
	for _, card := range reply.Batch.Cards {
		if card == nil {
			return nil, errSidecarMailReadEmpty
		}
		batch.cards = append(batch.cards, sidecarDeskBlockCardOf(card))
	}
	return batch, nil
}

func (self *sidecarMailOwnerSource) readBlockCards(ctx context.Context, request *sidecar.MailBlockRequest) (*sidecarDeskBlockBatch, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskBlockBatch, error) {
		reply, err := mail.blockRequest(ctx, request)
		if err != nil {
			return nil, err
		}
		return sidecarDeskBlockBatchOf(reply)
	})
}

// See sidecarMailCleanupSource.
func (self *sidecarMailOwnerSource) readBlockBatch(ctx context.Context, spam bool) (*sidecarDeskBlockBatch, error) {
	action := "batch"
	if spam {
		action = "spam"
	}
	return self.readBlockCards(ctx, &sidecar.MailBlockRequest{Action: action})
}

// See sidecarMailCleanupSource.
func (self *sidecarMailOwnerSource) previewBlockSender(ctx context.Context, messageId string) (*sidecarDeskBlockBatch, error) {
	ref, err := sidecar.ParseMailMessageRef(messageId)
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	return self.readBlockCards(ctx, &sidecar.MailBlockRequest{Action: "preview_sender", MessageId: &ref.Id})
}

// See sidecarMailCleanupSource.
func (self *sidecarMailOwnerSource) beginBlockSender(ctx context.Context, messageId string) (*sidecarDeskBlockBatch, error) {
	ref, err := sidecar.ParseMailMessageRef(messageId)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	return self.writeBlock(ctx, &sidecar.MailBlockRequest{Action: "sender", MessageId: &ref.Id}, sidecarDeskBlockBatchOf)
}

// See sidecarMailCleanupSource.
func (self *sidecarMailOwnerSource) decideBlock(ctx context.Context, key string, choice string) error {
	_, err := self.writeBlock(ctx, &sidecar.MailBlockRequest{Action: "decide", Key: key, Choice: choice}, nil)
	return err
}

// See sidecarMailCleanupSource.
func (self *sidecarMailOwnerSource) finishBlock(ctx context.Context, review string) (*sidecarDeskBlockBatch, error) {
	return self.writeBlock(ctx, &sidecar.MailBlockRequest{Action: "finish_reviewed", Review: review}, sidecarDeskBlockBatchOf)
}

// See sidecarMailBlockedSource.
func (self *sidecarMailOwnerSource) unblock(ctx context.Context, key string) error {
	_, err := self.writeBlock(ctx, &sidecar.MailBlockRequest{Action: "unblock", Key: key}, nil)
	return err
}

// Asks for one change of the blocks, once. answerOf reads its cards, nil where it
// answers none.
func (self *sidecarMailOwnerSource) writeBlock(
	ctx context.Context,
	request *sidecar.MailBlockRequest,
	answerOf func(reply *sidecar.MailBlockResult) (*sidecarDeskBlockBatch, error),
) (*sidecarDeskBlockBatch, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskBlockBatch, error) {
		reply, err := mail.blockRequest(ctx, request)
		if err != nil || answerOf == nil {
			return nil, err
		}
		return answerOf(reply)
	})
}

// See sidecarMailCleanupSource and sidecarMailBlockedSource.
func (self *sidecarMailOwnerSource) readBlockHistory(ctx context.Context) (*sidecarDeskBlockHistory, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskBlockHistory, error) {
		reply, err := mail.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "history"})
		if err != nil {
			return nil, err
		}
		if reply.History == nil || reply.History.Count < 0 {
			return nil, errSidecarMailReadEmpty
		}
		history := &sidecarDeskBlockHistory{blockedCount: int(reply.History.Count)}
		for _, entry := range reply.History.Entries {
			if entry == nil || entry.Card == nil || entry.Card.Key == "" {
				return nil, errSidecarMailReadEmpty
			}
			history.entries = append(history.entries, &sidecarDeskBlockEntry{
				card: sidecarDeskBlockCardOf(entry.Card), state: entry.State, failureId: entry.Failure, timeMillis: entry.Time,
				unsubscribeUrl: entry.UnsubscribeUrl, subscribeUrl: entry.SubscribeUrl, ruleId: entry.RuleId, kept: entry.Kept,
			})
		}
		return history, nil
	})
}
