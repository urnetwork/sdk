//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// The whole of a person's mail with somebody outside, on either plan: DESIGN-UI.md B1, B2, B10 to B12 and B14, 15-MAIL.md §15.5 and
// §15.9, gate.txt rows 2, 8 and 14. The app makes the proofs of what it sends (decision 1214).
func TestJourneyMailWithTheInternetOnCommunity(t *testing.T) {
	t.Parallel()
	journeyMailWithTheInternet(t, Community)
}

func TestJourneyMailWithTheInternetOnPro(t *testing.T) {
	t.Parallel()
	journeyMailWithTheInternet(t, Pro)
}

func journeyMailWithTheInternet(t *testing.T, plan Plan) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		if plan == Pro {
			app.Pay(Pro)
		}
		address := app.MakeAddress("dana")
		app.world.mailOnFor(t, app.NetworkId, 2)
		app.AllowReceiving()

		booking := &letter{From: "bookings", To: address, Subject: "Your booking", Text: "Table for two at eight. The menu is attached.",
			FileName: "menu.txt", FileText: "Soup, then fish.\r\n"}
		app.world.deliver(t, booking)
		id := app.AwaitMail(booking.Subject)
		app.ReadMail(id, "bookings@"+shopDomain, booking.Subject, "Table for two at eight.", booking.FileName)
		requireAlike(app, "the saved file", app.SaveFile(id, booking.FileName), []byte(booking.FileText))
		app.FindMail("menu", id)

		// the person's no, and then their yes, in both ways to send
		app.SendRefused(&draft{answers: id, text: "We come at nine."}, false)
		app.SendApproved(&draft{answers: id, text: "See you at eight."}, false)
		answer := app.world.awaitArrival(t, address, "See you at eight.")
		if answer.Subject != "Re: "+booking.Subject || len(answer.To) != 1 || answer.To[0] != "bookings@"+shopDomain {
			t.Fatalf("the shop gets %q for %q", answer.Subject, answer.To)
		}
		app.Restart()
		app.AwaitOnline()
		list := draft{from: address, to: "kitchen@" + shopDomain, subject: "What we don't eat", text: "The list is in the file.",
			file: app.file("list.txt", []byte("No nuts for Kim.\n"))}
		refused := list
		refused.text = "The old list is in the file."
		app.SendRefused(&refused, true)
		app.SendApproved(&list, true)
		app.world.awaitArrival(t, address, list.text)

		for _, arrival := range app.world.arrivals(t, address) {
			if strings.Contains(arrival.Message, "We come at nine.") || strings.Contains(arrival.Message, refused.text) {
				t.Fatalf("%s sent what its person refused: %s", app.Name, arrival.Message)
			}
			if arrival.Subject == list.subject && !strings.Contains(arrival.Message, "list.txt") {
				t.Fatalf("%s sent the message and not its file: %s", app.Name, arrival.Message)
			}
		}
	})
}

// Mail that comes while nothing of the person's runs waits at the shop, and is there after the app opens (§15.5). Then the person
// has enough of that sender: a block, which lasts through a restart, and its end (B25, B26).
func TestJourneyMailComesWhileTheAppIsClosedAndASenderIsBlocked(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		first := &letter{From: "news", To: address, Subject: "Our spring dates", Text: "We open again in March."}
		app.world.deliver(t, first)
		app.AwaitMail(first.Subject)

		closed := (*posted)(nil)
		app.away(func() {
			closed = app.world.post(t, &letter{From: "news", To: address, Subject: "The doors open", Text: "Come at ten."})
		})
		app.AwaitOnline()
		app.world.awaitPosted(t, closed, "taken")
		id := app.AwaitMail(closed.letter.Subject)
		app.ReadMail(id, "Come at ten.")

		app.BlockSender(id)
		app.Restart()
		app.AwaitOnline()
		again := &letter{From: "news", To: address, Subject: "Did you see it?", Text: "Our dates again."}
		app.world.awaitRefusal(t, again)
		app.UnblockSender("news@" + shopDomain)
		again.Subject = "Welcome back"
		app.world.deliver(t, again)
		app.AwaitMail(again.Subject)
	})
}
