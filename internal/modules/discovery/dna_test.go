package discovery

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func scores(d DNA) map[string]int {
	out := map[string]int{}
	for _, s := range d.Dimensions {
		out[s.Key] = s.Score
	}
	return out
}

func trips(n int, interests ...string) []DNATrip {
	out := make([]DNATrip, n)
	for i := range out {
		out[i] = DNATrip{Interests: interests}
	}
	return out
}

func TestDNAProfileOnly(t *testing.T) {
	d := ComputeDNA(DNAProfile{Interests: []string{"trekking", "mountains"}}, nil)
	s := scores(d)
	require.Zero(t, d.BasedOnSwipes)
	require.Equal(t, 100, s["nature"])
	require.Equal(t, 50, s["adventure"])
	require.Zero(t, s["food"])
	require.Len(t, d.Dimensions, 7)
	require.Equal(t, "nature", d.Dimensions[0].Key, "highest first")
}

func TestDNAEmptyProfile(t *testing.T) {
	d := ComputeDNA(DNAProfile{}, nil)
	for _, dim := range d.Dimensions {
		require.Zero(t, dim.Score, dim.Key)
	}
	require.Equal(t, "adventure", d.Dimensions[0].Key, "ties order by key")
}

func TestDNABehaviourShiftsScores(t *testing.T) {
	p := DNAProfile{Interests: []string{"beaches"}}
	before := scores(ComputeDNA(p, nil))
	after := ComputeDNA(p, trips(10, "trekking"))
	require.Equal(t, 10, after.BasedOnSwipes)
	require.Greater(t, scores(after)["adventure"], before["adventure"])
	require.Equal(t, 40, scores(after)["adventure"])
}

func TestDNATooFewSwipesIgnored(t *testing.T) {
	p := DNAProfile{Interests: []string{"beaches"}}
	d := ComputeDNA(p, trips(4, "trekking"))
	require.Zero(t, d.BasedOnSwipes)
	require.Equal(t, scores(ComputeDNA(p, nil)), scores(d))
}

func TestDNADeclaredSignals(t *testing.T) {
	s := scores(ComputeDNA(DNAProfile{
		Styles: []string{"backpacker", "adventure"}, GroupSize: sp("large"), BudgetBand: sp("budget"),
	}, nil))
	require.Equal(t, 100, s["budget"], "budget band plus backpacker, capped")
	require.Equal(t, 100, s["social"], "large groups lean social")
	require.Equal(t, 25, s["adventure"], "adventure style bonus")
}

func TestDNABudgetBehaviour(t *testing.T) {
	cheap := DNATrip{MinPricePerDay: i64(2000 * inr)}
	pricey := DNATrip{MinPricePerDay: i64(9000 * inr)}
	d := ComputeDNA(DNAProfile{}, []DNATrip{cheap, cheap, cheap, pricey, pricey})
	require.Equal(t, 24, scores(d)["budget"], "0.4 * 3/5")
}
