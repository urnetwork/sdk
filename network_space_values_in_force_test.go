package sdk

import (
	"slices"
	"sync"
	"testing"
)

// Of two saves that put their servers in force at once, the one that sets last
// sets the servers the space holds.
func TestNetworkSpaceSetValuesInForceSetsTheLatest(t *testing.T) {
	_, networkSpace, _ := testingOverlappingSavesSpace(t)
	laterDohUrls := []string{"https://192.0.2.54/dns-query"}
	saveBeside := sync.OnceFunc(func() {
		networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
			values.ControlDohUrlsIpv4 = laterDohUrls
		})
	})
	set := [][]string{}
	networkSpace.setValuesInForce(func(values *NetworkSpaceValues) {
		// the values are read; the other save writes and sets its own first
		saveBeside()
		set = append(set, values.ControlDohUrlsIpv4)
	}, controlDohValuesChanged)
	if len(set) != 2 || !slices.Equal(set[1], laterDohUrls) {
		t.Fatalf("the servers set were %v, want the later ones last", set)
	}
}
