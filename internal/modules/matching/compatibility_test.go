package matching

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func sp(s string) *string { return &s }

func full() CompatProfile {
	return CompatProfile{
		Interests: []string{"trekking", "mountains", "camping"}, Languages: []string{"en", "hi"}, Styles: []string{"adventure", "backpacker"},
		BudgetBand: sp("budget"), Pace: sp("balanced"), Smoking: sp("never"), Drinking: sp("sometimes"),
	}
}

func TestIdenticalProfilesAre100(t *testing.T) {
	c := Compatible(full(), full())
	require.Equal(t, 100, c.MatchPercent)
	require.Equal(t, []string{"camping", "mountains", "trekking"}, c.SharedInterests)
	require.Equal(t, []string{"en", "hi"}, c.SharedLanguages)
	require.Equal(t, []string{"adventure", "backpacker"}, c.SharedStyles)
	require.Equal(t, []string{ReasonSharedInterests, ReasonSharedLanguages, ReasonSharedStyles, ReasonSimilarBudget, ReasonSamePace, ReasonHabitsCompatible}, c.Reasons)
}

func TestNoSharedLanguageCapsAt64(t *testing.T) {
	b := full()
	b.Languages = []string{"ta"}
	c := Compatible(full(), b)
	require.Equal(t, 64, c.MatchPercent)
	require.InDelta(t, 0.85, c.Score, 1e-9, "ordering still uses the uncapped score")
	require.NotContains(t, c.Reasons, ReasonSharedLanguages)
}

func TestSignals(t *testing.T) {
	a, b := full(), full()
	b.Interests = []string{"trekking", "beaches"} // Jaccard 1/4
	b.Styles = []string{"adventure"}              // 1 of min(2,1)
	b.BudgetBand = sp("premium")                  // two bands apart
	b.Pace = sp("packed")                         // adjacent
	b.Smoking = sp("regularly")                   // clashes with never
	c := Compatible(a, b)
	want := 0.35*0.25 + 0.15 + 0.15*1 + 0.15*0.5 + 0.10*0.5 + 0.10*0.5
	require.InDelta(t, want, c.Score, 1e-9)
	require.Equal(t, []string{ReasonSharedLanguages, ReasonSharedStyles, ReasonSimilarBudget, ReasonSamePace, ReasonHabitsCompatible}, c.Reasons)
	require.Equal(t, Compatible(b, a).Score, c.Score, "symmetric")
}

func TestMissingData(t *testing.T) {
	c := Compatible(CompatProfile{}, CompatProfile{})
	require.Equal(t, 10, c.MatchPercent, "only habits count when nothing is filled in")
	require.Equal(t, []string{ReasonHabitsCompatible}, c.Reasons)

	c = Compatible(CompatProfile{Pace: sp("relaxed"), BudgetBand: sp("luxury")}, CompatProfile{Pace: sp("packed")})
	require.Equal(t, 10, c.MatchPercent, "far pace and a one-sided budget add nothing")
}

func TestDuplicateValuesCountOnce(t *testing.T) {
	a := CompatProfile{Interests: []string{"trekking", "trekking"}, Languages: []string{"en"}}
	b := CompatProfile{Interests: []string{"trekking"}, Languages: []string{"en", "en"}}
	c := Compatible(a, b)
	require.Equal(t, []string{"trekking"}, c.SharedInterests)
	require.InDelta(t, 0.35+0.15+0.10, c.Score, 1e-9)
}
