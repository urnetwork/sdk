//go:build !sidecar_page

package sdk

// api_balance_news.go -- when the compute balance is worth another read. The compute balance bar stands under the
// transfer balance bar and has no timer of its own: it hears of each transfer balance that this Api answered, and of
// what may have moved the compute balance, which is an act over this Api or a newer balance that another page read.
//
// Safe for concurrent use. The callbacks run on the goroutine of the request, so they only queue.

import (
	"net/http"
	"strings"

	"github.com/urnetwork/connect"
)

type apiBalanceNews struct {
	// a transfer balance answered
	transfer *connect.CallbackList[func()]
	// the compute balance's version as it was just read, 0 for one that is not known
	compute *connect.CallbackList[func(version int64)]
}

func newApiBalanceNews() *apiBalanceNews {
	return &apiBalanceNews{
		transfer: connect.NewCallbackList[func()](),
		compute:  connect.NewCallbackList[func(version int64)](),
	}
}

func (self *apiBalanceNews) listen(transfer func(), compute func(version int64)) Sub {
	transferId, computeId := self.transfer.Add(transfer), self.compute.Add(compute)
	return newSub(func() {
		self.transfer.Remove(transferId)
		self.compute.Remove(computeId)
	})
}

// Notes a request of this Api that was answered.
func (self *Api) noteBalanceNews(method string, requestUrl string) {
	path, ok := self.apiRequestPath(requestUrl)
	switch {
	case !ok:
	case method == http.MethodGet && path == "/subscription/balance":
		for _, transfer := range self.balanceNews.transfer.Get() {
			transfer()
		}
	case method == http.MethodPost && strings.HasPrefix(path, "/compute/"):
		self.tellComputeVersion(0)
	}
}

func (self *Api) tellComputeVersion(version int64) {
	for _, compute := range self.balanceNews.compute.Get() {
		compute(version)
	}
}
