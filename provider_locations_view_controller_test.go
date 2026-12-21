package sdk

import (
	"math"
	"testing"
)

func testing_expectNear(t *testing.T, expected float64, actual float64, tolerance float64) {
	t.Helper()
	if math.Abs(expected-actual) > tolerance {
		t.Fatalf("expected %f within %f, got %f", expected, tolerance, actual)
	}
}

func testing_plottableLocation(clientId *Id, lon float64, lat float64) *ConnectedProviderLocation {
	return &ConnectedProviderLocation{
		ClientId:           clientId,
		HasLocation:        true,
		HasCityCoordinates: true,
		CityLat:            lat,
		CityLon:            lon,
	}
}

func TestCentroidLongitudeIsTheHorizontalMeanDirection(t *testing.T) {
	// a single point is its own centroid
	testing_expectNear(t, 20, centroidLongitude([][2]float64{{20, 50}}), 1e-9)
	// two points straddling the date line average to 180, not 0
	testing_expectNear(
		t,
		180,
		math.Abs(centroidLongitude([][2]float64{{170, 0}, {-170, 0}})),
		1e-6,
	)
	// latitude weights: the near-pole point pulls less than the equatorial
	// one, so the centroid sits east of the plain longitude average of 5
	testing_expectNear(t, 6.6704, centroidLongitude([][2]float64{{0, 60}, {10, 0}}), 1e-3)
	// an empty set has no direction; resolves to 0
	testing_expectNear(t, 0, centroidLongitude(nil), 0)
}

func TestSignedLonDeltaIsTheOffsetFromTheReference(t *testing.T) {
	testing_expectNear(t, 0, signedLonDelta(10, 10), 0)
	// 170 is 20 degrees west of -170 across the date line, not 340 east
	testing_expectNear(t, -20, signedLonDelta(170, -170), 1e-9)
	testing_expectNear(t, 20, signedLonDelta(-170, 170), 1e-9)
	// both antipodes of the reference land at -180, the far-west end
	testing_expectNear(t, -180, signedLonDelta(180, 0), 1e-9)
	testing_expectNear(t, -180, signedLonDelta(-180, 0), 1e-9)
}

// testing_window builds a window from ids in the sdk's order (longest
// connected first), spread over distinct longitudes so every one is plottable.
func testing_window(t *testing.T, ids ...*Id) *ConnectedProviderLocationList {
	t.Helper()
	locations := NewConnectedProviderLocationList()
	for i, id := range ids {
		locations.Add(testing_plottableLocation(id, float64(10*i), 0))
	}
	return locations
}

type testing_selectedProviderLocationCounter func()

func (self testing_selectedProviderLocationCounter) SelectedProviderLocationChanged() {
	self()
}

type testing_selectedProviderLocationChangeListener struct {
	changed chan struct{}
}

func (self *testing_selectedProviderLocationChangeListener) SelectedProviderLocationChanged() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}
