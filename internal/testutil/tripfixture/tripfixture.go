// Package tripfixture seeds a small catalogue and users for integration tests
// of modules built on trips. Test-only; never imported by production code.
package tripfixture

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/ingest"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
)

// Now is the fixture clock start: 1 Oct 2026, 15:30 IST.
var Now = time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)

func fp(v float64) *float64 { return &v }

func dep(id, start, end string, price float64, availability string) ingest.Departure {
	return ingest.Departure{ExternalID: id, StartDate: start, EndDate: end, DepartureCity: "Delhi", PriceINR: fp(price), Availability: availability}
}

// Listings: Kedarkantha has three December/January departures, Gokarna a
// sold-out and an open one, Triund one in October, Spiti none (unplannable
// by departure, plannable by month).
func Listings() []ingest.Listing {
	base := func(id, destination string, days int, interests ...string) ingest.Listing {
		return ingest.Listing{
			ExternalID: id, SourceURL: "https://example.com/" + id, BookingURL: "https://example.com/" + id + "/book",
			Provider: ingest.Provider{Slug: "acme", Name: "Acme Treks"},
			Title:    destination + " Trip", Destination: destination, DurationDays: days, DurationNights: days - 1, Interests: interests,
		}
	}
	kk := base("kk", "Kedarkantha", 6, "trekking", "mountains")
	kk.Departures = []ingest.Departure{
		dep("kk-dec12", "2026-12-12", "2026-12-17", 9499, "available"),
		dep("kk-dec19", "2026-12-19", "2026-12-24", 9499, "available"),
		dep("kk-jan09", "2027-01-09", "2027-01-14", 9999, "available"),
	}
	gokarna := base("gokarna", "Gokarna", 3, "beaches")
	gokarna.Departures = []ingest.Departure{
		dep("gk-dec", "2026-12-11", "2026-12-13", 5499, "sold_out"),
		dep("gk-jan", "2027-01-15", "2027-01-17", 5999, "available"),
	}
	triund := base("triund", "Triund", 2, "trekking")
	triund.Departures = []ingest.Departure{dep("tr-oct", "2026-10-17", "2026-10-18", 2499, "available")}
	spiti := base("spiti", "Spiti Valley", 8, "road_trips")
	return []ingest.Listing{kk, gokarna, triund, spiti}
}

// Seed imports Listings through the ingest pipeline as published trips.
func Seed(t *testing.T, db *sqlx.DB, clk clock.Clock) {
	t.Helper()
	ctx := context.Background()
	ing := ingest.NewService(ingest.NewRepository(db), database.NewTxManager(db), clk, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	_, err := ing.PutSource(ctx, "fixtures", ingest.SourceInput{
		DisplayName: "Fixtures", BaseURL: "https://example.com", Enabled: true, AutoPublish: true,
		RightsBasis: ingest.BasisFirstParty, ImageAllowed: true, DescriptionAllowed: true, EvidenceRef: "test",
	})
	require.NoError(t, err)
	run, err := ing.Import(ctx, "fixtures", ingest.Batch{Trigger: ingest.TriggerSeed, Complete: true, Listings: Listings()})
	require.NoError(t, err)
	require.Zero(t, run.RejectedCount, run.Rejections)
}

// Trip returns the trip ID of a fixture listing.
func Trip(t *testing.T, db *sqlx.DB, externalID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, db.Get(&id, `SELECT trip_id FROM source_listings WHERE external_id = $1`, externalID))
	return id
}

// Departure returns the departure ID of a fixture departure.
func Departure(t *testing.T, db *sqlx.DB, externalID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, db.Get(&id, `SELECT id FROM trip_departures WHERE departure_key = $1`, "id:"+externalID))
	return id
}

// Person describes a test user's public profile.
type Person struct {
	Name   string // empty leaves the profile incomplete
	DOB    string // YYYY-MM-DD; empty leaves the profile incomplete
	Gender string
}

var phones int

// User creates an active user with the given profile fields.
func User(t *testing.T, db *sqlx.DB, p Person) uuid.UUID {
	t.Helper()
	phones++
	id := uuid.Must(uuid.NewV7())
	_, err := db.Exec(`INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, now())`, id, fmt.Sprintf("+9195%08d", phones))
	require.NoError(t, err)
	var dob, gender any
	if p.DOB != "" {
		dob = p.DOB
	}
	if p.Gender != "" {
		gender = p.Gender
	}
	_, err = db.Exec(`INSERT INTO user_profiles (user_id, display_name, date_of_birth, gender, home_city) VALUES ($1, $2, $3, $4, 'Pune')`,
		id, p.Name, dob, gender)
	require.NoError(t, err)
	return id
}
