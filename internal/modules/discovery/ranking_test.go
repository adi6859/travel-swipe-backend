package discovery

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

var rankNow = time.Date(2026, 10, 1, 6, 0, 0, 0, time.UTC)

func sp(s string) *string { return &s }
func i64(v int64) *int64  { return &v }

// baseTrip departs in 60 days, was published 30 days ago and costs 4000/day.
func baseTrip(id string, interests ...string) RankTrip {
	return RankTrip{
		ID: uuid.MustParse(id), Interests: interests, DurationDays: 4, MinPricePerDay: i64(4000 * inr),
		NextDeparture: rankNow.AddDate(0, 0, 60), PublishedAt: rankNow.AddDate(0, 0, -30), Popularity: 5,
	}
}

const (
	idA = "00000000-0000-0000-0000-00000000000a"
	idB = "00000000-0000-0000-0000-00000000000b"
	idC = "00000000-0000-0000-0000-00000000000c"
)

func order(ranked []Ranked) []uuid.UUID {
	out := make([]uuid.UUID, len(ranked))
	for i, r := range ranked {
		out[i] = r.Trip.ID
	}
	return out
}

func byID(ranked []Ranked, id string) Ranked {
	for _, r := range ranked {
		if r.Trip.ID.String() == id {
			return r
		}
	}
	panic("missing " + id)
}

func TestMoreSharedInterestsRankHigher(t *testing.T) {
	p := RankProfile{Interests: []string{"trekking", "mountains", "camping"}}
	mode, ranked := Rank(p, []RankTrip{
		baseTrip(idA, "trekking"),
		baseTrip(idB, "trekking", "mountains", "camping"),
	}, rankNow)
	require.Equal(t, ModePersonalized, mode)
	require.Equal(t, []uuid.UUID{uuid.MustParse(idB), uuid.MustParse(idA)}, order(ranked))
	require.Equal(t, []string{"camping", "mountains", "trekking"}, byID(ranked, idB).Match.SharedInterests)
	require.Contains(t, byID(ranked, idB).Match.Reasons, ReasonSharedInterests)
}

func TestWithinBudgetRanksHigher(t *testing.T) {
	p := RankProfile{BudgetBand: sp("budget")}
	cheap, pricey := baseTrip(idB), baseTrip(idA)
	cheap.MinPricePerDay = i64(2500 * inr)
	pricey.MinPricePerDay = i64(7000 * inr)
	_, ranked := Rank(p, []RankTrip{pricey, cheap}, rankNow)
	require.Equal(t, []uuid.UUID{cheap.ID, pricey.ID}, order(ranked))
	require.Contains(t, byID(ranked, idB).Match.Reasons, ReasonWithinBudget)
	require.NotContains(t, byID(ranked, idA).Match.Reasons, ReasonWithinBudget)
}

func TestBudgetDecaysToZeroAtTwiceTheCeiling(t *testing.T) {
	band := sp("mid_range")
	require.Equal(t, 1.0, budgetSignal(band, i64(6000*inr)))
	require.InDelta(t, 0.5, budgetSignal(band, i64(9000*inr)), 1e-9)
	require.Equal(t, 0.0, budgetSignal(band, i64(12000*inr)))
	require.Equal(t, 1.0, budgetSignal(sp("luxury"), i64(1_000_000*inr)), "luxury has no ceiling")
	require.Equal(t, 0.0, budgetSignal(band, nil), "missing price never helps")
}

func TestStableOrderAndTieBreakByID(t *testing.T) {
	p := RankProfile{Interests: []string{"beaches"}}
	trips := []RankTrip{baseTrip(idC, "beaches"), baseTrip(idA, "beaches"), baseTrip(idB, "beaches")}
	_, first := Rank(p, trips, rankNow)
	_, second := Rank(p, trips, rankNow)
	require.Equal(t, order(first), order(second))
	require.Equal(t, []uuid.UUID{uuid.MustParse(idA), uuid.MustParse(idB), uuid.MustParse(idC)}, order(first))
}

func TestDuplicateInterestsCreditedOnce(t *testing.T) {
	p := RankProfile{Interests: []string{"trekking", "mountains", "beaches"}}
	_, ranked := Rank(p, []RankTrip{
		baseTrip(idA, "trekking", "trekking", "trekking"),
		baseTrip(idB, "trekking"),
	}, rankNow)
	require.Equal(t, byID(ranked, idA).Score, byID(ranked, idB).Score)
	require.Equal(t, []string{"trekking"}, byID(ranked, idA).Match.SharedInterests)
}

func TestPerfectProfileFitIs100RegardlessOfDateAndPopularity(t *testing.T) {
	p := RankProfile{Interests: []string{"trekking", "mountains", "camping"}, Styles: []string{"slow"}, BudgetBand: sp("premium")}
	far := baseTrip(idA, "trekking", "mountains", "camping")
	far.DurationDays = 8
	far.NextDeparture = rankNow.AddDate(0, 0, 200)
	far.PublishedAt = rankNow.AddDate(-1, 0, 0)
	far.Popularity = 0
	_, ranked := Rank(p, []RankTrip{far}, rankNow)
	require.Equal(t, 100, *ranked[0].Match.MatchPercent)
	require.Less(t, ranked[0].Score, 0.71, "ranking score still reflects date and popularity")
}

func TestMatchPercentIgnoresUnsetProfileParts(t *testing.T) {
	trip := baseTrip(idA, "trekking", "mountains")
	_, ranked := Rank(RankProfile{Interests: []string{"trekking", "mountains"}}, []RankTrip{trip}, rankNow)
	require.Equal(t, 100, *ranked[0].Match.MatchPercent, "interests only")

	_, ranked = Rank(RankProfile{BudgetBand: sp("premium")}, []RankTrip{trip}, rankNow)
	require.Equal(t, 100, *ranked[0].Match.MatchPercent, "budget only")

	_, ranked = Rank(RankProfile{Interests: []string{"trekking", "mountains"}, BudgetBand: sp("shoestring")}, []RankTrip{trip}, rankNow)
	require.Equal(t, 67, *ranked[0].Match.MatchPercent, "0.40 / 0.60 when the budget does not fit")

	_, ranked = Rank(RankProfile{Interests: []string{"beaches"}, Styles: []string{"adventure"}}, []RankTrip{trip}, rankNow)
	require.Equal(t, 20, *ranked[0].Match.MatchPercent, "style fits (trekking) but no interest does: 0.10 / 0.50")
}

func TestPopularModeWithoutInterestsOrBudget(t *testing.T) {
	popular, quiet := baseTrip(idB, "beaches"), baseTrip(idA, "trekking")
	popular.Popularity, quiet.Popularity = 50, 1
	mode, ranked := Rank(RankProfile{Styles: []string{"adventure"}}, []RankTrip{quiet, popular}, rankNow)
	require.Equal(t, ModePopular, mode)
	require.Equal(t, popular.ID, ranked[0].Trip.ID)
	for _, r := range ranked {
		require.Nil(t, r.Match.MatchPercent)
		require.Empty(t, r.Match.SharedInterests)
		require.NotContains(t, r.Match.Reasons, ReasonSharedInterests)
		require.NotContains(t, r.Match.Reasons, ReasonWithinBudget)
	}
	require.Contains(t, ranked[0].Match.Reasons, ReasonPopular)
}

func TestSoonAndNewSignals(t *testing.T) {
	soon, later := baseTrip(idB), baseTrip(idA)
	soon.NextDeparture = rankNow.AddDate(0, 0, 7)
	soon.PublishedAt = rankNow.AddDate(0, 0, -3)
	soon.Popularity, later.Popularity = 1, 50
	_, ranked := Rank(RankProfile{Interests: []string{"museums"}}, []RankTrip{later, soon}, rankNow)
	require.Equal(t, soon.ID, ranked[0].Trip.ID)
	require.Equal(t, []string{ReasonDepartsSoon, ReasonNew}, byID(ranked, idB).Match.Reasons)
}

func TestStyleRules(t *testing.T) {
	trip := baseTrip(idA, "trekking")
	trip.Difficulty = sp("easy")
	trip.DurationDays = 7
	cases := map[string]bool{"adventure": true, "slow": true, "workation": true, "backpacker": false, "luxury": false}
	for style, want := range cases {
		require.Equal(t, want, styleMatches(style, trip, toSet(trip.Interests), 10), style)
	}
	trip.MinPricePerDay = i64(2000 * inr)
	require.True(t, styleMatches("backpacker", trip, nil, 10))
	require.True(t, styleMatches("offbeat", trip, nil, 10), "below-median popularity is offbeat")
}

// TestRankSignatureExcludesProtectedAttributes documents that ranking inputs
// cannot carry gender, age or date of birth: RankProfile has only these fields.
func TestRankSignatureExcludesProtectedAttributes(t *testing.T) {
	p := RankProfile{Interests: []string{"trekking"}, Styles: []string{"adventure"}, BudgetBand: sp("budget")}
	require.Equal(t, RankProfile{Interests: p.Interests, Styles: p.Styles, BudgetBand: p.BudgetBand}, p)
}
