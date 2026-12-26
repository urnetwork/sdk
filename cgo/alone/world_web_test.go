//go:build sidecar_alone

package alone

// world_web_test.go -- the web outside (server/sidecare2e/alone_world_web_test.go): a baker's site, which each app reaches as it
// reaches any other, through a provider of the network that the server finds for it.

import (
	"crypto/rand"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// Has a provider of the network lead to the baker's site from now on.
func (self *World) openWeb(t *testing.T) {
	t.Helper()
	self.ask(t, "/web/open", url.Values{})
}

// An address of the baker's site that nobody else opens.
func bakersPage(page string) string {
	return "https://cakes.example/" + page + "?door=" + strings.ToLower(rand.Text()[:12])
}

// How often address was opened, by anybody and from anywhere.
func (self *World) webOpened(t *testing.T, address string) (count int) {
	t.Helper()
	heard := []string{}
	if err := json.Unmarshal([]byte(self.ask(t, "/web/heard", url.Values{})), &heard); err != nil {
		t.Fatal(err)
	}
	for _, line := range heard {
		if strings.HasSuffix(address, "cakes.example"+strings.TrimPrefix(line, "GET ")) {
			count++
		}
	}
	return count
}
