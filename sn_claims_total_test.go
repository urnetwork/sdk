package sdk

import (
	"testing"
)

// Unknown until a claims read answers: a failed read before any answer leaves
// it unknown, and its own figure counts for nothing.
func TestSnClaimsTotalIsUnknownUntilAReadAnswers(t *testing.T) {
	var zero SnClaimsTotal
	if zero.Known {
		t.Fatal("a total no read has answered is known")
	}
	cases := []struct {
		name   string
		before *SnClaimsTotal
	}{
		{name: "no total yet", before: nil},
		{name: "the zero total", before: &SnClaimsTotal{}},
		// unknown, whatever figure it carries
		{name: "unknown with a figure", before: &SnClaimsTotal{ClaimableRao: 7_000_000}},
	}
	for _, c := range cases {
		if got := SnClaimsTotalAfterRead(c.before, false, 3_241_000_000); *got != (SnClaimsTotal{}) {
			t.Errorf("%s, then a failed read: total = %+v, want unknown", c.name, *got)
		}
	}
}

// An answer sets the total, 0 included; a failed read after it keeps it.
func TestSnClaimsTotalAfterRead(t *testing.T) {
	known := &SnClaimsTotal{Known: true, ClaimableRao: 3_241_000_000}
	cases := []struct {
		name         string
		before       *SnClaimsTotal
		answered     bool
		claimableRao int64
		want         SnClaimsTotal
	}{
		{name: "the first answer", before: nil, answered: true, claimableRao: 3_241_000_000,
			want: SnClaimsTotal{Known: true, ClaimableRao: 3_241_000_000}},
		{name: "an answer of nothing claimable is known", before: nil, answered: true, claimableRao: 0,
			want: SnClaimsTotal{Known: true}},
		{name: "a later answer replaces the total", before: known, answered: true, claimableRao: 1_210_000_000,
			want: SnClaimsTotal{Known: true, ClaimableRao: 1_210_000_000}},
		{name: "a claim paid everything", before: known, answered: true, claimableRao: 0,
			want: SnClaimsTotal{Known: true}},
		{name: "a failed read keeps the last answer's total", before: known, answered: false, claimableRao: 0,
			want: SnClaimsTotal{Known: true, ClaimableRao: 3_241_000_000}},
		{name: "a failed read's own figure counts for nothing", before: known, answered: false, claimableRao: 99,
			want: SnClaimsTotal{Known: true, ClaimableRao: 3_241_000_000}},
	}
	for _, c := range cases {
		if got := SnClaimsTotalAfterRead(c.before, c.answered, c.claimableRao); *got != c.want {
			t.Errorf("%s: total = %+v, want %+v", c.name, *got, c.want)
		}
	}
	// the total before is never changed in place
	was := *known
	SnClaimsTotalAfterRead(known, true, 0)
	if *known != was {
		t.Errorf("the total before changed: %+v", *known)
	}
}
