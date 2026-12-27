//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_category_reply.go -- an answer to a category's mail, which goes out
// from that category's address by the category's own rules (sidecar.MailSendArgs's
// Category), and from no other: any other would tell its reader who the person is.

import (
	"strings"
)

// Why mail to the category with that label cannot be answered, a SidecarMailReply*
// value: SidecarMailReplyOpen for none, and for a category the book says nothing
// of, since the core judges the answer itself.
func (self *sidecarDeskBook) categoryReplyBlocked(label string) string {
	if label == "" {
		return SidecarMailReplyOpen
	}
	if category := self.category(label); category != nil {
		switch category.state {
		case sidecarDeskCategoryPaused:
			return SidecarMailReplyCategoryPaused
		case sidecarDeskCategoryBurned:
			return SidecarMailReplyCategoryEnded
		}
	}
	return SidecarMailReplyOpen
}

// address with the label its category has now, the name before it kept, as the core
// answers from (sidecar.MailInboxRead.ReplyFrom); address itself where nothing says
// more.
func (self *sidecarDeskBook) categoryAddressNow(address string) string {
	category := self.categoryOf(address)
	if category == nil || category.label == "" {
		return address
	}
	name, domain, _ := strings.Cut(address, "@")
	label, zone, ok := strings.Cut(domain, ".")
	if !ok || strings.EqualFold(label, category.label) {
		return address
	}
	return name + "@" + category.label + "." + zone
}
