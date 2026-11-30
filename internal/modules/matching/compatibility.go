// Package matching finds co-travellers on a trip and Travel Matches across a
// traveller's plans, and serves public traveller profiles.
package matching

import (
	"math"
	"sort"
)

const (
	wInterests = 0.35
	wLanguages = 0.15
	wStyles    = 0.15
	wBudget    = 0.15
	wPace      = 0.10
	wHabits    = 0.10

	// noSharedLanguageCap keeps two people who cannot talk to each other out
	// of the top matches.
	noSharedLanguageCap = 64

	ReasonSharedInterests  = "shared_interests"
	ReasonSharedLanguages  = "shared_languages"
	ReasonSimilarBudget    = "similar_budget"
	ReasonSamePace         = "same_pace"
	ReasonSharedStyles     = "shared_styles"
	ReasonHabitsCompatible = "habits_compatible"
)

var (
	budgetIndex = map[string]int{"shoestring": 0, "budget": 1, "mid_range": 2, "premium": 3, "luxury": 4}
	paceIndex   = map[string]int{"relaxed": 0, "balanced": 1, "packed": 2}
)

// CompatProfile is the travel-profile subset compatibility reads. It has no
// gender, age, date of birth, home city or phone by construction.
type CompatProfile struct {
	Interests  []string
	Languages  []string
	Styles     []string
	BudgetBand *string
	Pace       *string
	Smoking    *string
	Drinking   *string
}

type Compatibility struct {
	MatchPercent    int
	Score           float64
	SharedInterests []string
	SharedLanguages []string
	SharedStyles    []string
	Reasons         []string
}

// Compatible scores two travellers. The result is symmetric.
func Compatible(a, b CompatProfile) Compatibility {
	sharedInterests, unionInterests := overlap(a.Interests, b.Interests)
	sharedLanguages, _ := overlap(a.Languages, b.Languages)
	sharedStyles, _ := overlap(a.Styles, b.Styles)

	interests := 0.0
	if unionInterests > 0 {
		interests = float64(len(sharedInterests)) / float64(unionInterests)
	}
	languages := 0.0
	if len(sharedLanguages) > 0 {
		languages = 1
	}
	styles := 0.0
	if n := min(len(distinct(a.Styles)), len(distinct(b.Styles))); n > 0 {
		styles = float64(len(sharedStyles)) / float64(n)
	}
	budget := 0.0
	if ia, ok := index(budgetIndex, a.BudgetBand); ok {
		if ib, ok := index(budgetIndex, b.BudgetBand); ok {
			budget = 1 - math.Abs(float64(ia-ib))/4
		}
	}
	pace := 0.0
	if ia, ok := index(paceIndex, a.Pace); ok {
		if ib, ok := index(paceIndex, b.Pace); ok {
			pace = map[int]float64{0: 1, 1: 0.5}[abs(ia-ib)]
		}
	}
	habits := (habitFit(a.Smoking, b.Smoking) + habitFit(a.Drinking, b.Drinking)) / 2

	signals := []struct {
		reason string
		value  float64
		weight float64
	}{
		{ReasonSharedInterests, interests, wInterests},
		{ReasonSharedLanguages, languages, wLanguages},
		{ReasonSharedStyles, styles, wStyles},
		{ReasonSimilarBudget, budget, wBudget},
		{ReasonSamePace, pace, wPace},
		{ReasonHabitsCompatible, habits, wHabits},
	}
	score := 0.0
	for _, s := range signals {
		score += s.weight * s.value
	}
	pct := int(math.Round(100 * score))
	if len(sharedLanguages) == 0 {
		pct = min(pct, noSharedLanguageCap)
	}

	sort.SliceStable(signals, func(i, j int) bool { return signals[i].weight*signals[i].value > signals[j].weight*signals[j].value })
	reasons := []string{}
	for _, s := range signals {
		if s.value >= 0.5 {
			reasons = append(reasons, s.reason)
		}
	}
	return Compatibility{
		MatchPercent: pct, Score: score, Reasons: reasons,
		SharedInterests: sharedInterests, SharedLanguages: sharedLanguages, SharedStyles: sharedStyles,
	}
}

// habitFit is 0 when one traveller never does it and the other does it
// regularly, otherwise 1 (missing answers count as compatible).
func habitFit(a, b *string) float64 {
	if a == nil || b == nil {
		return 1
	}
	if (*a == "never" && *b == "regularly") || (*a == "regularly" && *b == "never") {
		return 0
	}
	return 1
}

func distinct(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// overlap returns the sorted shared values and the size of the union.
func overlap(a, b []string) ([]string, int) {
	sa, sb := distinct(a), distinct(b)
	shared := []string{}
	for x := range sa {
		if sb[x] {
			shared = append(shared, x)
		}
	}
	sort.Strings(shared)
	return shared, len(sa) + len(sb) - len(shared)
}

func index(m map[string]int, v *string) (int, bool) {
	if v == nil {
		return 0, false
	}
	i, ok := m[*v]
	return i, ok
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
