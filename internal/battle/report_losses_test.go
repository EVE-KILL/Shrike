package battle

import (
	"slices"
	"testing"
)

func TestReportSideLookupMatchesOrderedMembership(t *testing.T) {
	sides := []ReportSide{{Corps: []int64{0, 5}, Alliances: []int64{0, 6, 8}}, {Corps: []int64{5, 9}, Alliances: []int64{8}}}
	lookup := NewSideLookup(sides)
	for _, corp := range []int64{-1, 0, 5, 9, 100} {
		for _, alliance := range []int64{-1, 0, 6, 8, 100} {
			k := ReportLoss{CorpID: corp, AllianceID: alliance}
			if got, want := lookup.VictimSide(k), VictimSide(k, sides); got != want {
				t.Fatalf("corp %d alliance %d got side %d, want %d", corp, alliance, got, want)
			}
		}
	}
}

func TestReportLargestFilteredLossesKeepTiesInInputOrder(t *testing.T) {
	const at = "2026-01-01T10:00:00Z"
	var losses []ReportLoss
	for i, value := range []float64{10, 4, 8, 4, 4, 4, 1, 4, 16} {
		losses = append(losses, ReportLoss{ID: int64(i), Time: at, Value: value})
	}
	summary := SummarizeLosses(at, at, nil, losses, LossFilter{MinISK: 4})
	var ids []int64
	for _, loss := range summary.Biggest {
		ids = append(ids, loss.ID)
	}
	if !slices.Equal(ids, []int64{8, 0, 2, 1, 3, 4}) || summary.LossCount != 8 {
		t.Fatalf("largest %v, filtered count %d", ids, summary.LossCount)
	}
}
