package crews

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
)

// TestEligibilityFormsAgree evaluates the Go form (admission paths) and the
// SQL form (discovery) on every user and crew pair of one fixture set.
func TestEligibilityFormsAgree(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	repo := f.svc.repo
	person := func(name, dob, gender string) uuid.UUID {
		return tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: dob, Gender: gender})
	}

	owner := f.woman(t, "Owner")
	member := f.woman(t, "Member")
	users := map[string]uuid.UUID{
		"woman":       f.woman(t, "Asha"),
		"man":         f.man(t, "Ravi"),
		"no_gender":   person("Sam", "1996-06-15", ""),
		"incomplete":  person("", "1996-06-15", "female"),
		"no_dob":      person("Nia", "", "female"),
		"turns_26":    person("Isha", "2000-10-01", "female"), // 26 on the fixture day (IST)
		"still_25":    person("Jaya", "2000-10-02", "female"),
		"removed":     f.woman(t, "Rina"),
		"blocks":      f.woman(t, "Bina"),
		"blocked_by":  f.woman(t, "Tara"),
		"at_cap":      f.woman(t, "Uma"),
		"below_cap":   f.woman(t, "Vani"),
		"left_before": f.woman(t, "Wini"),
	}

	young, old := 25, 26
	crewIn := func(creatorDOB string, womenOnly bool, minAge, maxAge *int) uuid.UUID {
		in := monthInput(f, "2026-12")
		in.WomenOnly, in.MinAge, in.MaxAge = womenOnly, minAge, maxAge
		return f.create(t, person("Creator", creatorDOB, "female"), in).Crew.ID
	}
	crews := map[string]uuid.UUID{
		"open":       f.create(t, owner, monthInput(f, "2026-12")).Crew.ID,
		"women_only": crewIn("1996-06-15", true, nil, nil),
		"max_25":     crewIn("2001-06-15", false, nil, &young),
		"min_26":     crewIn("1996-06-15", false, &old, nil),
	}
	open := crews["open"]
	f.join(t, open, member, RoleMember)
	f.join(t, open, users["removed"], RoleMember)
	f.leave(t, open, users["removed"], ReasonRemoved)
	f.join(t, open, users["left_before"], RoleMember)
	f.leave(t, open, users["left_before"], "left")
	f.block(t, users["blocks"], member)
	f.block(t, owner, users["blocked_by"])

	fill := func(user uuid.UUID, n int) {
		for range n {
			f.join(t, f.create(t, f.woman(t, "Filler"), monthInput(f, "2027-01")).Crew.ID, user, RoleMember)
		}
	}
	fill(users["at_cap"], maxActiveMemberships)
	fill(users["below_cap"], maxActiveMemberships-1)
	closed := f.create(t, f.woman(t, "Filler"), monthInput(f, "2027-01")).Crew.ID
	f.join(t, closed, users["below_cap"], RoleMember)
	_, err := f.db.Exec(`UPDATE crews SET status = 'archived' WHERE id = $1`, closed)
	require.NoError(t, err, "archived crews do not count toward the cap")

	want := map[string]map[string]string{
		"open": {
			"incomplete": ReasonProfileIncomplete, "no_dob": ReasonProfileIncomplete,
			"removed": ReasonRemoved, "blocks": reasonBlocked, "blocked_by": reasonBlocked, "at_cap": ReasonCrewLimit,
		},
		"women_only": {
			"man": ReasonWomenOnly, "no_gender": ReasonWomenOnly,
			"incomplete": ReasonProfileIncomplete, "no_dob": ReasonProfileIncomplete, "at_cap": ReasonCrewLimit,
		},
		"max_25": {
			"woman": ReasonAgeRange, "man": ReasonAgeRange, "no_gender": ReasonAgeRange, "turns_26": ReasonAgeRange,
			"removed": ReasonAgeRange, "blocks": ReasonAgeRange, "blocked_by": ReasonAgeRange, "at_cap": ReasonAgeRange,
			"below_cap": ReasonAgeRange, "left_before": ReasonAgeRange,
			"incomplete": ReasonProfileIncomplete, "no_dob": ReasonProfileIncomplete,
		},
		"min_26": {
			"still_25": ReasonAgeRange, "incomplete": ReasonProfileIncomplete, "no_dob": ReasonProfileIncomplete,
			"at_cap": ReasonCrewLimit,
		},
	}

	now := f.clk.Now()
	today := plans.Today(now)
	for crewName, crewID := range crews {
		c, err := repo.crew(ctx, crewID)
		require.NoError(t, err)
		for userName, userID := range users {
			a, err := repo.applicant(ctx, userID, crewID)
			require.NoError(t, err)
			goReason := eligibility(c.rules(), a, now)
			sqlOK, err := repo.eligibleBySQL(ctx, userID, crewID, today)
			require.NoError(t, err)
			require.Equal(t, want[crewName][userName], goReason, "%s joining %s (Go form)", userName, crewName)
			require.Equal(t, goReason == "", sqlOK, "%s joining %s: Go says %q, SQL says %t", userName, crewName, goReason, sqlOK)
		}
	}
}
