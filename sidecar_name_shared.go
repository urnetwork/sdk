//go:build !ios_extension

package sdk

// sidecar_name_shared.go -- what the network name's screens share with ur.io's page: how a long list is shown, and which
// name a sender's address has.

import (
	"net/mail"
	"strings"
)

// How a list is shown (SizeId; DESIGN-UI.md's Small, Medium and Large).
const (
	// up to 12: the rows
	SidecarNameSizeSmall = "small"
	// 13 to 100: a heading over the row that starts a group
	SidecarNameSizeMedium = "medium"
	// from 101 on: the count, a search field, and more rows as the person scrolls
	SidecarNameSizeLarge = "large"
)

func sidecarNameSize(count int) string {
	switch {
	case count <= 12:
		return SidecarNameSizeSmall
	case count <= 100:
		return SidecarNameSizeMedium
	}
	return SidecarNameSizeLarge
}

// Every network's addresses are under it.
const sidecarNameRoot = "ur.network"

// The network's name in a sender's address, for Report this name in a message's menu: "ravenwood" of
// sam@ravenwood.ur.network and of shop@quiet-heron-4821.ravenwood.ur.network. "" for an address that is under no
// network's name, whose menu has no such entry. It may be the network's permanent address, which the server knows too.
func SidecarNameOfMailAddress(address string) string {
	if parsed, err := mail.ParseAddress(address); err == nil {
		address = parsed.Address
	}
	at := strings.LastIndex(address, "@")
	if at < 0 {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address[at+1:])), ".")
	under, ok := strings.CutSuffix(host, "."+sidecarNameRoot)
	if !ok {
		return ""
	}
	name := under[strings.LastIndex(under, ".")+1:]
	for _, char := range name {
		if (char < 'a' || 'z' < char) && (char < '0' || '9' < char) && char != '-' {
			return ""
		}
	}
	return name
}
