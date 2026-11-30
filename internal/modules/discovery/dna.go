package discovery

import (
	"math"
	"sort"
)

// Travel DNA blends declared preferences with recent positive swipes. Skips are
// never inputs, so rejecting trips cannot lower a score.
const (
	dnaDeclaredWeight  = 0.6
	dnaBehaviourWeight = 0.4
	// dnaInterestsForFull: two matching interests make the declared part full.
	dnaInterestsForFull = 2
	dnaStyleBonus       = 0.25
	dnaBackpackerBonus  = 0.2
)

type dnaDimension struct {
	key       string
	interests map[string]bool
	styles    map[string]bool
}

var dnaDimensions = []dnaDimension{
	{key: "adventure", interests: setOf("trekking", "camping", "water_sports", "cycling", "road_trips"), styles: setOf("adventure", "offbeat")},
	{key: "nature", interests: setOf("mountains", "beaches", "wildlife", "camping", "trekking")},
	{key: "culture", interests: setOf("heritage", "architecture", "museums", "spirituality", "festivals", "local_culture", "art"), styles: setOf("slow")},
	{key: "food", interests: setOf("street_food", "fine_dining", "cafes")},
	{key: "social", interests: setOf("nightlife", "festivals", "music")},
	{key: "photography", interests: setOf("photography", "wildlife")},
}

const dnaBudgetKey = "budget"

var budgetBandLean = map[string]float64{
	"shoestring": 1.0,
	"budget":     0.8,
	"mid_range":  0.5,
	"premium":    0.25,
	"luxury":     0.1,
}

var groupSizeSocial = map[string]float64{"large": 1.0, "medium": 0.5}

// DNAProfile is the part of the travel profile Travel DNA may use.
type DNAProfile struct {
	Interests  []string
	Styles     []string
	GroupSize  *string
	BudgetBand *string
}

// DNATrip is one positively swiped trip.
type DNATrip struct {
	Interests      []string
	MinPricePerDay *int64
}

// ComputeDNA scores every dimension 0-100, highest first (ties by key).
// Behaviour counts only from dnaMinSwipes positive swipes.
func ComputeDNA(p DNAProfile, swipes []DNATrip) DNA {
	interests, styles := toSet(p.Interests), toSet(p.Styles)
	useBehaviour := len(swipes) >= dnaMinSwipes

	out := DNA{Dimensions: make([]DNAScore, 0, len(dnaDimensions)+1)}
	if useBehaviour {
		out.BasedOnSwipes = len(swipes)
	}
	for _, dim := range dnaDimensions {
		declared := float64(countIn(interests, dim.interests)) / dnaInterestsForFull
		if anyIn(styles, dim.styles) {
			declared += dnaStyleBonus
		}
		if dim.key == "social" && p.GroupSize != nil {
			declared = math.Max(declared, groupSizeSocial[*p.GroupSize])
		}
		behaviour := 0.0
		if useBehaviour {
			hits := 0
			for _, s := range swipes {
				if anyIn(toSet(s.Interests), dim.interests) {
					hits++
				}
			}
			behaviour = float64(hits) / float64(len(swipes))
		}
		out.Dimensions = append(out.Dimensions, DNAScore{Key: dim.key, Score: blend(declared, behaviour, useBehaviour)})
	}

	declared := 0.0
	if p.BudgetBand != nil {
		declared = budgetBandLean[*p.BudgetBand]
	}
	if styles["backpacker"] {
		declared += dnaBackpackerBonus
	}
	behaviour := 0.0
	if useBehaviour {
		hits := 0
		for _, s := range swipes {
			if s.MinPricePerDay != nil && *s.MinPricePerDay <= budgetCeilingPerDay["budget"] {
				hits++
			}
		}
		behaviour = float64(hits) / float64(len(swipes))
	}
	out.Dimensions = append(out.Dimensions, DNAScore{Key: dnaBudgetKey, Score: blend(declared, behaviour, useBehaviour)})

	sort.SliceStable(out.Dimensions, func(i, j int) bool {
		a, b := out.Dimensions[i], out.Dimensions[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Key < b.Key
	})
	return out
}

func blend(declared, behaviour float64, useBehaviour bool) int {
	declared = math.Min(1, declared)
	if !useBehaviour {
		return int(math.Round(100 * declared))
	}
	return int(math.Round(100 * (dnaDeclaredWeight*declared + dnaBehaviourWeight*behaviour)))
}

func countIn(values, set map[string]bool) int {
	n := 0
	for v := range values {
		if set[v] {
			n++
		}
	}
	return n
}

func anyIn(values, set map[string]bool) bool {
	return countIn(values, set) > 0
}

func setOf(values ...string) map[string]bool {
	return toSet(values)
}
