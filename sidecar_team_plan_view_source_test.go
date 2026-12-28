//go:build !ios_extension && !js

package sdk

// sidecar_team_plan_view_source_test.go -- the calls of buying a Team as the server
// sees them, and what its answers are read as.

import (
	"net/http"
	"testing"

	"github.com/urnetwork/connect"
)

func TestSidecarTeamStoreProductIdsAreTheStores(t *testing.T) {
	connect.AssertEqual(t, SidecarTeamStoreProductIds().getAll(), []string{"team.seats3.monthly", "team.seats3.yearly"})
}

func TestSidecarTeamPlanReachesItsRoutes(t *testing.T) {
	server := newTeamTestServer()
	ctx, api := newTestApi(t, server)
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, "")
	api.SetByJwt(networkJwt)
	source := newSidecarTeamPlanApiSource(api)
	connect.AssertEqual(t, source.networkId(), credentialTestNetworkId)

	server.set("GET /network/team-billing", 0, `{"team":true,"subscriptions":[{"market":"apple","term":"month","seats":3,"next_seats":3,"renews":true,"period_end_time":"2026-12-24T00:00:00Z"}],`+
		`"seats":{"paid":3,"used":3,"waiting":1,"next":3,"least":3,"most":1000,"storage_byte_count":30000000000,"waiting_members":[{"member_id":"`+teamTestMemberId+`","email":"new@team-test.example","wait_time":"2026-12-24T00:00:00Z"}]},`+
		`"offer":{"first_seats":3,"web":[{"term":"month","first_seats_usd":10,"seat_usd":10.10,"transfer_overage_usd_per_tib":3},{"term":"week","first_seats_usd":1,"seat_usd":1},{"term":"year","first_seats_usd":80}],`+
		`"store_products":[{"product_id":"team.test","term":"month","seats":3}]},"pro":[{"market":"google","credit_usd":2.5},{"market":"stripe"}],"seat_storage_byte_count":10000000000}`)
	billing, err := source.billing(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, billing.team, true)
	connect.AssertEqual(t, billing.on(), true)
	connect.AssertEqual(t, billing.subscriptions[0].endMillis, int64(1798070400000))
	connect.AssertEqual(t, billing.seats.members[0].email, "new@team-test.example")
	// a term that isn't known, and one with half its prices, are not for sale
	connect.AssertEqual(t, billing.web, []sidecarTeamWebOffer{{term: SidecarTeamTermMonth, firstSeatCents: 1000, seatCents: 1010, transferTibCents: 300}})
	connect.AssertEqual(t, billing.store, []sidecarTeamStoreOffer{{term: SidecarTeamTermMonth, productId: "team.test", seats: 3}})
	connect.AssertEqual(t, billing.pros, []sidecarTeamPlanPro{{market: "google", creditKnown: true, creditCents: 250}, {market: "stripe"}})
	connect.AssertEqual(t, billing.notForSale, "")
	connect.AssertEqual(t, []int64{billing.seats.storageByteCount, billing.storageByteCount(4)}, []int64{30_000_000_000, 40_000_000_000})
	// a Team from before the seats keeps its own amount, whatever its seats
	billing.seats.fixed = true
	connect.AssertEqual(t, billing.storageByteCount(4), int64(0))
	server.set("GET /network/team-billing", 0, `{"team":true,"subscriptions":[{"market":"stripe","term":"month","seats":2,"ended":true},{"market":"apple","term":"month","seats":3,"renews":true}],"seats":{"paid":5}}`)
	billing, err = source.billing(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []bool{billing.billed(), billing.sellsFurther()}, []bool{true, true})
	connect.AssertEqual(t, billing.billedSeats(), int64(3))
	server.set("GET /network/team-billing", 0, `{"team":false,"subscriptions":[],"payment_due":false,"not_for_sale":"own_storage"}`)
	billing, err = source.billing(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, billing.notForSale, SidecarComputeReasonOwnStorage)
	connect.AssertEqual(t, billing.move, false)
	server.set("GET /network/team-billing", 0, `{"team":false,"not_for_sale":"own_storage","move":true}`)
	billing, err = source.billing(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, billing.move, true)
	server.set("GET /network/team-billing", 0, `{}`)
	if billing, err := source.billing(ctx); err == nil || billing != nil {
		t.Fatal("took an answer that is not the route's")
	}
	server.set("GET /network/team-billing", http.StatusForbidden, "")
	_, err = source.billing(ctx)
	connect.AssertEqual(t, sidecarTeamErrorOf(err).code, SidecarTeamErrorRole)

	ownerJwt := teamTestNetworkJwt(t, credentialTestNetworkId, credentialTestUserId)
	server.set("POST /network/team-create", 0, `{"network_id":"`+credentialTestNetworkId+`","by_jwt":"`+ownerJwt+`"}`)
	secret, err := source.create(ctx)
	connect.AssertEqual(t, err, nil)
	// an Api that no store of the app's keeps gives the new sign-in to the app
	connect.AssertEqual(t, secret.text(), ownerJwt)
	server.set("POST /network/team-create", 0, `{"error":{"code":"already_team","message":"This network is a team already."}}`)
	secret, err = source.create(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, secret.text(), "")
	server.set("POST /network/team-create", 0, `{"error":{"code":"not_owner","message":"Only the network's owner converts it into a team."}}`)
	_, err = source.create(ctx)
	connect.AssertEqual(t, sidecarTeamErrorOf(err).code, "not_owner")

	server.set("POST /network/team-checkout", 0, `{"ui_mode":"hosted","checkout_url":"https://pay.example/1"}`)
	url, err := source.checkout(ctx, SidecarTeamTermYear, 5)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, url, "https://pay.example/1")
	server.set("POST /network/team-checkout", 0, `{"checkout_url":"http://pay.example/1"}`)
	if url, err := source.checkout(ctx, SidecarTeamTermYear, 5); err == nil || url != "" {
		t.Fatal("took a page that is not https")
	}

	server.set("POST /network/team-seats-quote", 0, `{"quote":{"from_seats":3,"from_next_seats":3,"seats":4,"amount_now":512,"currency":"usd","proration_time":9,"renew_time":"2026-12-24T00:00:00Z","term":"month"}}`)
	quote, err := source.quote(ctx, 4)
	connect.AssertEqual(t, err, nil)
	if _, err := source.quote(ctx, 5); err == nil {
		t.Fatal("took the price of other seats")
	}
	server.set("POST /network/team-seats", 0, `{"seats":4,"next_seats":4}`)
	connect.AssertEqual(t, source.setSeats(ctx, quote), nil)
	server.set("POST /network/team-seats", 0, `{"error":{"code":"seats_in_use","message":"3 people hold a seat.","min_seats":3}}`)
	refusal := source.setSeats(ctx, quote).(*sidecarTeamPlanError)
	connect.AssertEqual(t, refusal.code, SidecarTeamPlanErrorInUse)
	connect.AssertEqual(t, refusal.minSeats, int64(3))

	bodies := []string{}
	for _, request := range server.seen() {
		connect.AssertEqual(t, request.byJwt, networkJwt)
		if request.body != "" {
			bodies = append(bodies, request.body)
		}
	}
	change := `{"seats":4,"from_seats":3,"from_next_seats":3,"amount_now":512,"currency":"usd","proration_time":9}`
	connect.AssertEqual(t, bodies, []string{
		`{}`, `{}`, `{}`, `{"term":"year","seats":5}`, `{"term":"year","seats":5}`, `{"seats":4}`, `{"seats":5}`, change, change,
	})
}
