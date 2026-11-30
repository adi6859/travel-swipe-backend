package discovery

import (
	"math"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
)

// Ranking policy. Weights sum to 1; every signal is normalised to [0,1].
// Gender, age and date of birth are deliberately not inputs.
const (
	wInterests = 0.40
	wBudget    = 0.20
	wStyle     = 0.10
	wSoon      = 0.15
	wPopular   = 0.10
	wNew       = 0.05

	popularModePopular = 0.6
	popularModeSoon    = 0.4

	// reasonThreshold: a signal is explained when it reaches half its maximum.
	reasonThreshold = 0.5

	inr = 100 // paise per rupee
)

const (
	ReasonSharedInterests = "shared_interests"
	ReasonWithinBudget    = "within_budget"
	ReasonTravelStyle     = "travel_style"
	ReasonDepartsSoon     = "departs_soon"
	ReasonPopular         = "popular"
	ReasonNew             = "new"
)

// budgetCeilingPerDay is the per-day price (paise) each band considers within
// budget; luxury has no ceiling.
var budgetCeilingPerDay = map[string]int64{
	"shoestring": 1500 * inr,
	"budget":     3000 * inr,
	"mid_range":  6000 * inr,
	"premium":    12000 * inr,
}

// RankProfile is the part of the travel profile ranking may use.
type RankProfile struct {
	Interests  []string
	Styles     []string
	BudgetBand *string
}

func (p RankProfile) personalized() bool {
	return len(p.Interests) > 0 || p.BudgetBand != nil
}

type RankTrip struct {
	ID             uuid.UUID
	Interests      []string
	Difficulty     *string
	DurationDays   int
	MinPricePerDay *int64
	NextDeparture  time.Time
	PublishedAt    time.Time
	Popularity     int
}

type Ranked struct {
	Trip  RankTrip
	Score float64
	Match Match
}

type signals struct {
	interests, budget, style, soon, popular, fresh float64
	shared                                         []string
}

// Rank scores and orders trips for p as of now (score descending, then trip
// ID ascending).
func Rank(p RankProfile, trips []RankTrip, now time.Time) (Mode, []Ranked) {
	mode := ModePopular
	if p.personalized() {
		mode = ModePersonalized
	}
	maxPop, medianPop := popularityStats(trips)
	userInterests := toSet(p.Interests)
	today := dateOnly(now)

	out := make([]Ranked, 0, len(trips))
	for _, t := range trips {
		s := signals{
			soon:    linearDecay(float64(daysBetween(today, dateOnly(t.NextDeparture))), 14, 120),
			popular: popularitySignal(t.Popularity, maxPop),
			fresh:   linearDecay(now.Sub(t.PublishedAt).Hours()/24, 14, 60),
		}
		var r Ranked
		if mode == ModePersonalized {
			s.interests, s.shared = interestSignal(userInterests, len(p.Interests), t.Interests)
			s.budget = budgetSignal(p.BudgetBand, t.MinPricePerDay)
			s.style = styleSignal(p.Styles, t, medianPop)
			r = Ranked{Trip: t, Score: personalizedScore(s), Match: personalizedMatch(p, s)}
		} else {
			r = Ranked{Trip: t, Score: popularModePopular*s.popular + popularModeSoon*s.soon, Match: popularMatch(s)}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Trip.ID.String() < out[j].Trip.ID.String()
	})
	return mode, out
}

func personalizedScore(s signals) float64 {
	return wInterests*s.interests + wBudget*s.budget + wStyle*s.style +
		wSoon*s.soon + wPopular*s.popular + wNew*s.fresh
}

// personalizedMatch builds the card explanation. match_percent measures profile
// fit only, so departure date and popularity never inflate it, and only over
// the profile parts the user filled in. Personalized mode guarantees interests
// or a budget band, so the weight total is never zero.
func personalizedMatch(p RankProfile, s signals) Match {
	var fit, total float64
	if len(p.Interests) > 0 {
		fit, total = fit+wInterests*s.interests, total+wInterests
	}
	if p.BudgetBand != nil {
		fit, total = fit+wBudget*s.budget, total+wBudget
	}
	if len(p.Styles) > 0 {
		fit, total = fit+wStyle*s.style, total+wStyle
	}
	pct := int(math.Round(100 * fit / total))
	return Match{
		MatchPercent:    &pct,
		SharedInterests: s.shared,
		Reasons: reasons([]weighted{
			{ReasonSharedInterests, s.interests, wInterests},
			{ReasonWithinBudget, s.budget, wBudget},
			{ReasonTravelStyle, s.style, wStyle},
			{ReasonDepartsSoon, s.soon, wSoon},
			{ReasonPopular, s.popular, wPopular},
			{ReasonNew, s.fresh, wNew},
		}),
	}
}

func popularMatch(s signals) Match {
	return Match{
		SharedInterests: []string{},
		Reasons: reasons([]weighted{
			{ReasonDepartsSoon, s.soon, popularModeSoon},
			{ReasonPopular, s.popular, popularModePopular},
			{ReasonNew, s.fresh, wNew},
		}),
	}
}

type weighted struct {
	code   string
	value  float64
	weight float64
}

// reasons lists signals at or above the threshold, strongest contribution
// first; ties keep the given order.
func reasons(ws []weighted) []string {
	kept := make([]weighted, 0, len(ws))
	for _, w := range ws {
		if w.value >= reasonThreshold {
			kept = append(kept, w)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].value*kept[i].weight > kept[j].value*kept[j].weight })
	out := make([]string, len(kept))
	for i, w := range kept {
		out[i] = w.code
	}
	return out
}

// interestSignal credits each distinct shared interest once; three shared
// interests (or all of a smaller selection) is a full match.
func interestSignal(user map[string]bool, userCount int, trip []string) (float64, []string) {
	shared := []string{}
	seen := map[string]bool{}
	for _, slug := range trip {
		if user[slug] && !seen[slug] {
			seen[slug] = true
			shared = append(shared, slug)
		}
	}
	sort.Strings(shared)
	denom := min(3, userCount)
	if denom == 0 {
		return 0, shared
	}
	return math.Min(1, float64(len(shared))/float64(denom)), shared
}

func budgetSignal(band *string, pricePerDay *int64) float64 {
	if band == nil || pricePerDay == nil {
		return 0
	}
	ceiling, limited := budgetCeilingPerDay[*band]
	if !limited {
		return 1
	}
	p, c := float64(*pricePerDay), float64(ceiling)
	switch {
	case p <= c:
		return 1
	case p >= 2*c:
		return 0
	default:
		return 1 - (p-c)/c
	}
}

func styleSignal(styles []string, t RankTrip, medianPop float64) float64 {
	tripInterests := toSet(t.Interests)
	for _, style := range styles {
		if styleMatches(style, t, tripInterests, medianPop) {
			return 1
		}
	}
	return 0
}

func styleMatches(style string, t RankTrip, interests map[string]bool, medianPop float64) bool {
	price := int64(-1)
	if t.MinPricePerDay != nil {
		price = *t.MinPricePerDay
	}
	switch style {
	case "adventure":
		hard := t.Difficulty != nil && (*t.Difficulty == "difficult" || *t.Difficulty == "challenging")
		return hard || interests["trekking"] || interests["water_sports"]
	case "backpacker":
		return price >= 0 && price <= budgetCeilingPerDay["budget"]
	case "comfort", "luxury":
		return price >= budgetCeilingPerDay["mid_range"]
	case "slow":
		return t.DurationDays >= 6
	case "offbeat":
		return float64(t.Popularity) < medianPop
	case "workation":
		return t.DurationDays >= 7
	}
	return false
}

func popularitySignal(pop, maxPop int) float64 {
	if maxPop <= 0 || pop <= 0 {
		return 0
	}
	return math.Log1p(float64(pop)) / math.Log1p(float64(maxPop))
}

func popularityStats(trips []RankTrip) (int, float64) {
	if len(trips) == 0 {
		return 0, 0
	}
	pops := make([]int, len(trips))
	maxPop := 0
	for i, t := range trips {
		pops[i] = t.Popularity
		maxPop = max(maxPop, t.Popularity)
	}
	sort.Ints(pops)
	mid := len(pops) / 2
	if len(pops)%2 == 1 {
		return maxPop, float64(pops[mid])
	}
	return maxPop, float64(pops[mid-1]+pops[mid]) / 2
}

// linearDecay is 1 up to full, 0 from zero on, linear in between.
func linearDecay(x, full, zero float64) float64 {
	switch {
	case x <= full:
		return 1
	case x >= zero:
		return 0
	default:
		return (zero - x) / (zero - full)
	}
}

func toSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

// dateOnly is t's Indian calendar date at UTC midnight, comparable with
// departure dates.
func dateOnly(t time.Time) time.Time {
	y, m, d := t.In(catalog.IST).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func daysBetween(from, to time.Time) int {
	return int(to.Sub(from).Hours() / 24)
}
