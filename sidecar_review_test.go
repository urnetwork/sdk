//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Lets what was asked and told settle, in less time than an act that waits for
// another device takes to look again.
func testReviewSettle() {
	time.Sleep(time.Second)
	synctest.Wait()
}

// Texts read again keep a switch only while the words are those accepted.
func TestReviewTextsThatChangeAreAcceptedAgain(t *testing.T) {
	held := &sidecarHeldReview[SidecarProgramScheduleTerms]{}
	held.ask(SidecarReviewAskModel, "writer", testReviewDisclosure, 3)
	held.ask(SidecarReviewAskModel, "reader", testReviewDisclosure, 3)
	held.ask(SidecarReviewAskReviewer, "writer", testReviewDisclosure, 3)
	connect.AssertEqual(t, len(held.asks), 2)
	connect.AssertEqual(t, held.asks[0].Agents.getAll(), []string{"writer", "reader"})
	connect.AssertEqual(t, held.disclosureIds(), []string{testReviewDisclosure})

	accept := func() {
		held.setTexts([]*SidecarDisclosureText{testReviewText(3)})
		for _, ask := range held.asks {
			ask.Accepted = true
		}
	}
	accept()
	held.setTexts([]*SidecarDisclosureText{testReviewText(3)})
	connect.AssertEqual(t, held.accepted(), true)

	other := testReviewText(3)
	other.TextRevision = 2
	for _, texts := range [][]*SidecarDisclosureText{{other}, {testReviewText(4)}, nil} {
		accept()
		held.setTexts(texts)
		connect.AssertEqual(t, held.accepted(), false)
	}
}
