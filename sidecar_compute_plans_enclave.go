//go:build !ios_extension

package sdk

// sidecar_compute_plans_enclave.go -- the rules of starting an enclave (DESIGN-UI
// T67): which sellers may be chosen, what each costs beside the cheapest, and
// whether the terms the device answered are the ones the person chose.
//
// No seller is ever chosen for the person, not even the only one (QD-2177):
// whoever holds the machine is a matter of trust, not of price. A price that
// does not agree with itself, or a holder that can't be named, is left out.
// A connected cloud's price is for comparison. It leads to that cloud's own
// setup and can never reach a launch here.

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

const (
	// a reserve covers 30 days, by the hour
	sidecarComputeReserveHours = int64(30 * 24)

	// the roles, as the core names them
	sidecarComputeRoleIndexer = "indexer"
	sidecarComputeRoleTask    = "agents"

	// the provider that is told apart from the unnamed holders
	sidecarComputeProviderCathedral = "cathedral"

	sidecarComputeEnclaveStopped = "stopped"
	sidecarComputeEnclaveRunning = "running"
	sidecarComputeEnclaveFailed  = "failed"
)

// The states of a start that is on its way or done.
var sidecarComputeEnclaveStarted = []string{"requested", "creating", "attesting", "provisioned", "joining", sidecarComputeEnclaveRunning}

// A machine the network's verified listing names. The region is what its holder
// says and proves nothing.
type sidecarComputeMachine struct {
	shape       string
	provider    string
	hourNanoUsd int64
	label       string
	regionClaim string
}

// Whether the machine names its holder in the one way that can be shown.
func (self *sidecarComputeMachine) readable() bool {
	if !sidecarComputeWord(self.shape) || !sidecarComputeWord(self.provider) || self.hourNanoUsd <= 0 || !sidecarComputeRegion(self.regionClaim) {
		return false
	}
	if self.provider == sidecarComputeProviderCathedral {
		return self.label == ""
	}
	return slices.Contains([]string{"AP", "A1", "A2"}, self.label)
}

// The price of an enclave in a cloud the person connected, with nothing of
// their account in it.
type sidecarComputeCloudOffer struct {
	cloud       string
	regionClaim string
	shape       string
	label       string
	holder      string
	disclosure  string
	hourNanoUsd int64
}

// What a connected cloud's holder could do, for the app's words.
const (
	// AWS, and whoever holds the AWS account, could change what it boots
	SidecarComputeCloudHolderCouldChange = "holder_could_change"
	// the person's devices check everything it boots
	SidecarComputeCloudChecked = "checked"
	// the devices check its chip and firmware, and Google vouches for the rest
	SidecarComputeCloudPartlyChecked = "partly_checked"
)

// What the row's own signed line says, by its id: "" when the row is not one of
// those this version can put in words, for another shape, or unpriced.
func (self *sidecarComputeCloudOffer) holderLine(shape string) string {
	if shape == "" || self.shape != shape || self.hourNanoUsd <= 0 || math.MaxInt64/sidecarComputeReserveHours < self.hourNanoUsd {
		return ""
	}
	switch self.cloud {
	case "aws":
		if self.holder == "AWS" && self.label == "AP" && slices.Contains([]string{"us-east-2", "eu-west-1"}, self.regionClaim) &&
			self.disclosure == "AWS, and whoever holds this AWS account, could change what it boots without your devices seeing" {
			return SidecarComputeCloudHolderCouldChange
		}
	case "gcp":
		if self.holder != "Google Cloud" || !slices.Contains([]string{"us-central1", "europe-west3", "europe-west4", "asia-southeast1"}, self.regionClaim) {
			return ""
		}
		switch {
		case self.label == "A1" && self.disclosure == "Your devices check everything it boots":
			return SidecarComputeCloudChecked
		case self.label == "AP" && self.disclosure == "Your devices check its chip's report and its firmware. Google vouches for the rest of what it boots":
			return SidecarComputeCloudPartlyChecked
		}
	}
	return ""
}

// The rows of the connected clouds for the shape: all of them or none. One row
// that can't be put in words, or two for one cloud and region, says the read
// can't be trusted to compare.
func sidecarComputeCloudOffersFor(offers []sidecarComputeCloudOffer, shape string) []sidecarComputeCloudOffer {
	seen := map[[2]string]bool{}
	for i := range offers {
		place := [2]string{offers[i].cloud, offers[i].regionClaim}
		if offers[i].holderLine(shape) == "" || seen[place] {
			return nil
		}
		seen[place] = true
	}
	return offers
}

// A saved enclave: one that runs, or one that can be started again on the terms
// it was made with.
type sidecarComputeEnclave struct {
	enclaveId   string
	name        string
	state       string
	incarnation int64
	role        string
	shape       string
	provider    string
	keeper      bool
	// its privacy tier as the core says it, and whether that is off
	tierId  string
	tierOff bool
}

func (self *sidecarComputeEnclave) known() bool {
	return 0 < self.incarnation && self.enclaveId != "" && self.name != "" && sidecarComputeLine(self.name) &&
		(self.role == sidecarComputeRoleIndexer || self.role == sidecarComputeRoleTask)
}

func (self *sidecarComputeEnclave) restartable() bool {
	return self.known() && self.state == sidecarComputeEnclaveStopped && self.incarnation < math.MaxInt64
}

func (self *sidecarComputeEnclave) running() bool {
	return self.known() && self.state == sidecarComputeEnclaveRunning
}

// What the enclaves say of a start whose own answer was lost: nil when it is there,
// that it failed, or that nobody knows. A state that can't be read is no start.
func (self *sidecarComputeLaunchPlan) startedAmong(enclaves []sidecarComputeEnclave) error {
	for _, enclave := range enclaves {
		if enclave.enclaveId != self.terms.enclaveId || enclave.incarnation < self.terms.incarnation {
			continue
		}
		switch {
		case slices.Contains(sidecarComputeEnclaveStarted, enclave.state):
			return nil
		case enclave.state == sidecarComputeEnclaveFailed:
			return &sidecarComputeActError{id: SidecarComputeErrorFailed}
		}
	}
	return &sidecarComputeActError{id: SidecarComputeErrorUnanswered}
}

// An enclave's month that is set aside.
type sidecarComputeReserve struct {
	enclaveId   string
	endMillis   int64
	leftNanoUsd int64
	open        bool
}

// The running enclave's own open month, nil for none or when two claim it.
func (self *sidecarComputeEnclave) reservedMonth(reserves []sidecarComputeReserve) *sidecarComputeReserve {
	if !self.running() {
		return nil
	}
	var month *sidecarComputeReserve
	for i := range reserves {
		if reserves[i].open && reserves[i].enclaveId == self.enclaveId {
			if month != nil {
				return nil
			}
			month = &reserves[i]
		}
	}
	return month
}

// What T67 compares, as it was last read.
type sidecarComputeEnclaveMarket struct {
	sellers  []sidecarComputeSeller
	machines []sidecarComputeMachine
	clouds   []sidecarComputeCloudOffer
}

// The sellers whose 30 days are exactly 720 of their hours, the cheapest first
// and else in the order given. A quote that does not agree with itself is not
// one to sign for.
func (self *sidecarComputeEnclaveMarket) sellersOf(shape string) []sidecarComputeSeller {
	sellers := []sidecarComputeSeller{}
	for _, seller := range self.sellers {
		if seller.shape == shape && strings.TrimSpace(seller.provider) != "" && 0 < seller.hourNanoUsd &&
			seller.hourNanoUsd <= math.MaxInt64/sidecarComputeReserveHours &&
			seller.reserveNanoUsd == seller.hourNanoUsd*sidecarComputeReserveHours {
			sellers = append(sellers, seller)
		}
	}
	slices.SortStableFunc(sellers, func(a sidecarComputeSeller, b sidecarComputeSeller) int {
		return cmp.Compare(a.reserveNanoUsd, b.reserveNanoUsd)
	})
	return sellers
}

// One row to choose from: a seller, with the machine it would run on when it is
// a new enclave, or a connected cloud's price.
type sidecarComputeEnclaveOffer struct {
	seller sidecarComputeSeller
	// nil for a restart, which goes back to where it was
	machine *sidecarComputeMachine
	// nil for a seller
	cloud *sidecarComputeCloudOffer
}

func (self *sidecarComputeEnclaveOffer) hourNanoUsd() int64 {
	if self.cloud != nil {
		return self.cloud.hourNanoUsd
	}
	return self.seller.hourNanoUsd
}

// The offer by a name that stays while it is the same choice, whatever its
// price does.
func (self *sidecarComputeEnclaveOffer) key() string {
	if self.cloud != nil {
		return "cloud:" + self.cloud.cloud + ":" + self.cloud.regionClaim
	}
	return "seller:" + self.seller.provider
}

// The machines of the verified listing that a seller prices the same, the
// cheapest first and a tie in the listing's own order, which is the core's.
func (self *sidecarComputeEnclaveMarket) machineOffers(shape string) []sidecarComputeEnclaveOffer {
	sellers := self.sellersOf(shape)
	offers := []sidecarComputeEnclaveOffer{}
	for i := range self.machines {
		machine := &self.machines[i]
		if machine.shape != shape || !machine.readable() || sidecarComputeCount(self.machines, func(other sidecarComputeMachine) bool {
			return other.shape == shape && other.provider == machine.provider
		}) != 1 || sidecarComputeCount(self.sellers, func(seller sidecarComputeSeller) bool {
			return seller.shape == shape && seller.provider == machine.provider
		}) != 1 {
			continue
		}
		for _, seller := range sellers {
			if seller.provider == machine.provider && seller.hourNanoUsd == machine.hourNanoUsd {
				offers = append(offers, sidecarComputeEnclaveOffer{seller: seller, machine: machine})
			}
		}
	}
	sidecarComputeSortOffers(offers)
	return offers
}

// The rows of T67 for the shape. A restart has the one seller it was made with.
func (self *sidecarComputeEnclaveMarket) offers(shape string, restart *sidecarComputeEnclave) []sidecarComputeEnclaveOffer {
	if restart != nil {
		offers := []sidecarComputeEnclaveOffer{}
		for _, seller := range self.sellersOf(restart.shape) {
			if seller.provider == restart.provider {
				offers = append(offers, sidecarComputeEnclaveOffer{seller: seller})
			}
		}
		return offers
	}
	offers := self.machineOffers(shape)
	for i := range self.clouds {
		if self.clouds[i].holderLine(shape) != "" {
			offers = append(offers, sidecarComputeEnclaveOffer{cloud: &self.clouds[i]})
		}
	}
	sidecarComputeSortOffers(offers)
	return offers
}

func sidecarComputeSortOffers(offers []sidecarComputeEnclaveOffer) {
	slices.SortStableFunc(offers, func(a sidecarComputeEnclaveOffer, b sidecarComputeEnclaveOffer) int {
		return cmp.Compare(a.hourNanoUsd(), b.hourNanoUsd())
	})
}

// What is asked of the device before a launch: what the person chose. The
// device answers with terms of its own making.
type sidecarComputeLaunchSpec struct {
	name    string
	reserve bool
	// a restart names the enclave alone, and its saved settings the rest
	startId  string
	shape    string
	provider string
	role     string
}

// What the device would launch, as it read it anew.
type sidecarComputeLaunchTerms struct {
	enclaveId   string
	name        string
	incarnation int64
	shape       string
	role        string
	provider    string
	label       string
	regionClaim string
	egress      string
	keeper      bool
	// who can read the network's mail there, a SidecarMailReaders* value
	readers           string
	hourNanoUsd       int64
	reserveMonth      bool
	reserveNanoUsd    int64
	disclosureVersion int64
	needsDisclosure   bool
}

// The person's choice on T67.
type sidecarComputeLaunchChoice struct {
	name string
	role string
	// the shape the network's mail needs, for a new indexer
	indexerShape string
	reserve      bool
	offer        sidecarComputeEnclaveOffer
	restart      *sidecarComputeEnclave
}

// The request for the choice, and whether it may be made from market as it is
// now: the seller still offers exactly what was chosen.
func (self *sidecarComputeLaunchChoice) spec(market *sidecarComputeEnclaveMarket) (sidecarComputeLaunchSpec, bool) {
	none := sidecarComputeLaunchSpec{}
	seller := self.offer.seller
	if self.offer.cloud != nil || self.name == "" || !sidecarComputeLine(self.name) {
		return none, false
	}
	same := 0
	for _, offer := range market.offers(seller.shape, self.restart) {
		if offer.cloud != nil || offer.seller.provider != seller.provider {
			continue
		}
		if offer.seller != seller {
			return none, false
		}
		if self.restart == nil && (offer.machine == nil || self.offer.machine == nil || *offer.machine != *self.offer.machine) {
			return none, false
		}
		same += 1
	}
	if same != 1 {
		return none, false
	}
	if restart := self.restart; restart != nil {
		if !restart.restartable() || restart.name != self.name || restart.shape != seller.shape ||
			restart.provider != seller.provider || restart.role != self.role {
			return none, false
		}
		return sidecarComputeLaunchSpec{name: self.name, reserve: self.reserve, startId: restart.enclaveId}, true
	}
	if self.role == sidecarComputeRoleIndexer && (self.indexerShape == "" || seller.shape != self.indexerShape) {
		return none, false
	}
	return sidecarComputeLaunchSpec{
		name: self.name, reserve: self.reserve, shape: seller.shape, provider: seller.provider, role: self.role,
	}, true
}

// Whether the device's terms are the choice, to the last figure: a changed
// price, holder, region or shape never reaches a confirmation.
func (self *sidecarComputeLaunchChoice) matches(terms *sidecarComputeLaunchTerms) bool {
	seller := self.offer.seller
	reserveNanoUsd := int64(0)
	if self.reserve {
		reserveNanoUsd = seller.reserveNanoUsd
	}
	if terms == nil || terms.enclaveId == "" || terms.name != self.name || terms.shape != seller.shape || terms.role != self.role ||
		terms.provider != seller.provider || terms.hourNanoUsd != seller.hourNanoUsd || terms.disclosureVersion <= 0 ||
		terms.reserveMonth != self.reserve || terms.reserveNanoUsd != reserveNanoUsd || terms.egress == "" {
		return false
	}
	if restart := self.restart; restart != nil {
		if terms.incarnation != restart.incarnation+1 || terms.enclaveId != restart.enclaveId || terms.keeper != restart.keeper {
			return false
		}
	} else {
		machine := self.offer.machine
		if machine == nil || terms.keeper || terms.incarnation != 1 || terms.egress != "auto" ||
			terms.label != machine.label || terms.regionClaim != machine.regionClaim {
			return false
		}
	}
	if terms.provider == sidecarComputeProviderCathedral {
		return terms.label == "" && 2 <= terms.disclosureVersion
	}
	return terms.label != ""
}

func sidecarComputeCount[T any](values []T, is func(value T) bool) int {
	count := 0
	for _, value := range values {
		if is(value) {
			count += 1
		}
	}
	return count
}

// One line of plain text: no control character, and no mark that turns the
// direction of what is around it.
func sidecarComputeLine(text string) bool {
	return !strings.ContainsFunc(text, func(c rune) bool {
		return unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c)
	})
}

// A name with no space in it, as a shape's or a provider's.
func sidecarComputeWord(text string) bool {
	return text != "" && sidecarComputeLine(text) && !strings.ContainsFunc(text, unicode.IsSpace)
}

// What a holder says of where it is: a place's name and nothing that could be
// read as more.
func sidecarComputeRegion(text string) bool {
	return strings.TrimSpace(text) == text && sidecarComputeLine(text) && !strings.ContainsFunc(text, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.Is(unicode.Nd, c) && !unicode.IsMark(c) && !strings.ContainsRune(" -.,", c)
	})
}
