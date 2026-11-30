package crews

import (
	"strconv"
	"time"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
)

// rules are a crew's own admission rules.
type rules struct {
	WomenOnly bool
	MinAge    *int
	MaxAge    *int
}

// applicant is what eligibility needs to know about a user relative to one
// crew, loaded by Repository.applicant.
type applicant struct {
	Complete    bool       `db:"complete"`
	Gender      *string    `db:"gender"`
	DateOfBirth *time.Time `db:"date_of_birth"`
	ActiveCrews int        `db:"active_crews"`
	Removed     bool       `db:"removed"`
	Blocked     bool       `db:"blocked"`
}

// eligibility returns "" when the applicant may join a crew with rules r at
// now, otherwise the first failing reason. Admission paths call it inside the
// crew lock; eligibleSQL is the same rule for discovery.
func eligibility(r rules, a applicant, now time.Time) string {
	switch {
	case !a.Complete || a.DateOfBirth == nil:
		return ReasonProfileIncomplete
	case a.Blocked:
		return reasonBlocked
	case a.Removed:
		return ReasonRemoved
	case r.WomenOnly && (a.Gender == nil || *a.Gender != "female"):
		return ReasonWomenOnly
	}
	age := matching.AgeOn(*a.DateOfBirth, now)
	if (r.MinAge != nil && age < *r.MinAge) || (r.MaxAge != nil && age > *r.MaxAge) {
		return ReasonAgeRange
	}
	if a.ActiveCrews >= maxActiveMemberships {
		return ReasonCrewLimit
	}
	return ""
}

// activeCrewsSQL counts the active memberships of the user bound to userArg
// in crews that are still running.
func activeCrewsSQL(userArg string) string {
	return `(SELECT count(*) FROM crew_members am JOIN crews ac ON ac.id = am.crew_id
		WHERE am.user_id = ` + userArg + ` AND am.left_at IS NULL AND ac.status IN ('open', 'closed'))`
}

// removedSQL holds when the user was ever removed from crew c.
func removedSQL(userArg string) string {
	return `EXISTS (SELECT 1 FROM crew_members rm WHERE rm.crew_id = c.id AND rm.user_id = ` + userArg + ` AND rm.exit_reason = 'removed')`
}

// blockedSQL holds when the user and any active member of crew c are in a
// block relationship.
func blockedSQL(userArg string) string {
	return `EXISTS (SELECT 1 FROM crew_members bm WHERE bm.crew_id = c.id AND bm.left_at IS NULL
		AND NOT ` + safety.NotBlockedSQL(userArg, "bm.user_id") + `)`
}

// eligibleSQL is eligibility as a predicate on crew alias c for the user
// bound to userArg, with today's IST date bound to todayArg.
func eligibleSQL(userArg, todayArg string) string {
	return `EXISTS (SELECT 1 FROM user_profiles ep
		WHERE ep.user_id = ` + userArg + ` AND ep.display_name <> '' AND ep.date_of_birth IS NOT NULL
		  AND (NOT c.women_only OR ep.gender = 'female')
		  AND (c.min_age IS NULL OR ep.date_of_birth <= ` + todayArg + `::date - make_interval(years => c.min_age))
		  AND (c.max_age IS NULL OR ep.date_of_birth > ` + todayArg + `::date - make_interval(years => c.max_age + 1)))
		AND NOT ` + removedSQL(userArg) + `
		AND NOT ` + blockedSQL(userArg) + `
		AND ` + activeCrewsSQL(userArg) + ` < ` + strconv.Itoa(maxActiveMemberships)
}
