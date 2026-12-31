package sdk

import (
	"encoding/json"
	"math"
	"testing"
)

// One provider's speed may be larger than an int: the list keeps every provider,
// and that one's speed is the largest int.
func TestFindProvidersDecodeKeepsTheListBesideALargeSpeed(t *testing.T) {
	result := FindProviders2Result{}
	if err := json.Unmarshal([]byte(`{"providers": [
		{"client_id": "00000000-0000-0000-0000-000000000041", "estimated_bytes_per_second": 5000000, "has_estimated_bytes_per_second": true, "tier": 2, "intermediary_ids": ["00000000-0000-0000-0000-000000000043"], "location": {"city": "Palo Alto"}},
		{"client_id": "00000000-0000-0000-0000-000000000042", "estimated_bytes_per_second": 9223372036854775807, "has_estimated_bytes_per_second": true, "tier": 1},
		null
	]}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.ProviderStats == nil || result.ProviderStats.Len() != 3 {
		t.Fatalf("providers = %+v, want three", result.ProviderStats)
	}
	first := result.ProviderStats.Get(0)
	if first.EstimatedBytesPerSecond != 5000000 || !first.HasEstimatedBytesPerSecond || first.Tier != 2 ||
		first.ClientId == nil || first.IntermediaryIds == nil || first.IntermediaryIds.Len() != 1 ||
		first.Location == nil || first.Location.City != "Palo Alto" {
		t.Errorf("first provider = %+v", first)
	}
	if fast := result.ProviderStats.Get(1); fast.EstimatedBytesPerSecond != math.MaxInt || fast.Tier != 1 {
		t.Errorf("fast provider = %+v, want the largest int", fast)
	}
	if result.ProviderStats.Get(2) != nil {
		t.Errorf("a null provider = %+v", result.ProviderStats.Get(2))
	}

	list := FindProvidersProviderList{}
	if err := json.Unmarshal([]byte(`[{"estimated_bytes_per_second": "fast"}]`), &list); err == nil {
		t.Error("a speed that is no number decoded")
	}
	if err := json.Unmarshal([]byte(`[]`), &list); err != nil || list.Len() != 0 {
		t.Errorf("an empty list = %+v, %v", list.values, err)
	}
}

func TestClampToIntSize(t *testing.T) {
	for _, c := range []struct {
		value  int64
		maxInt int64
		want   int64
	}{
		{value: 5000000, maxInt: math.MaxInt32, want: 5000000},
		{value: math.MaxInt32, maxInt: math.MaxInt32, want: math.MaxInt32},
		{value: math.MaxInt32 + 1, maxInt: math.MaxInt32, want: math.MaxInt32},
		{value: math.MaxInt64, maxInt: math.MaxInt32, want: math.MaxInt32},
		{value: math.MinInt64, maxInt: math.MaxInt32, want: math.MinInt32},
		{value: math.MaxInt64, maxInt: math.MaxInt64, want: math.MaxInt64},
		{value: math.MinInt64, maxInt: math.MaxInt64, want: math.MinInt64},
	} {
		if got := clampToIntSize(c.value, c.maxInt); got != c.want {
			t.Errorf("clamp %d to %d = %d, want %d", c.value, c.maxInt, got, c.want)
		}
	}
}
