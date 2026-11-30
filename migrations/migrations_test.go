package migrations_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/migrations"
)

func TestEmbeddedMigrationsPresent(t *testing.T) {
	t.Parallel()

	names, err := fs.Glob(migrations.Files(), "*.sql")
	require.NoError(t, err)
	require.Contains(t, names, "00001_auth_schema.sql")
	require.Contains(t, names, "00002_travel_profile.sql")
	require.Contains(t, names, "00003_trip_catalogue.sql")
	require.Contains(t, names, "00004_trip_discovery.sql")
	require.Contains(t, names, "00005_traveller_matching.sql")
	require.Contains(t, names, "00006_social_waves.sql")
	require.Contains(t, names, "00007_nearby_travellers.sql")
	require.Contains(t, names, "00008_travel_crews.sql")
	require.Contains(t, names, "00009_notifications.sql")
}

func TestNotificationConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	violates := func(err error, constraint string) {
		t.Helper()
		require.Error(t, err)
		require.Contains(t, err.Error(), constraint)
	}

	users := make([]uuid.UUID, 2)
	sessions := make([]uuid.UUID, 2)
	for i := range users {
		users[i], sessions[i] = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
		_, err := db.ExecContext(ctx, `INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, $3)`,
			users[i], "+91984444445"+string(rune('0'+i)), now)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO auth_sessions (id, user_id, expires_at) VALUES ($1, $2, $3)`,
			sessions[i], users[i], now.Add(time.Hour))
		require.NoError(t, err)
	}
	a, b := users[0], users[1]

	event := uuid.Must(uuid.NewV7())
	_, err := db.ExecContext(ctx, `
		INSERT INTO outbox_events (event_id, type, actor_id, payload, created_at, next_attempt_at)
		VALUES ($1, 'wave_received', $2, '{}', $3, $3)`, event, a, now)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO outbox_events (event_id, type, payload, created_at, next_attempt_at) VALUES ($1, 'x', '{}', $2, $2)`, event, now)
	violates(err, "outbox_events_event_id_key")

	notify := func(recipient, actor uuid.UUID, category string) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO notifications (id, event_id, recipient_id, actor_id, type, category, subject_type, subject_id, created_at)
			VALUES ($1, $2, $3, $4, 'wave_received', $5, 'user', $4, $6)`,
			uuid.Must(uuid.NewV7()), event, recipient, actor, category, now)
		return err
	}
	violates(notify(b, a, "billing"), "notifications_category_valid")
	violates(notify(a, a, "social"), "notifications_not_self")
	require.NoError(t, notify(b, a, "social"))
	violates(notify(b, a, "social"), "notifications_once_per_event")

	device := func(user, session uuid.UUID, token, platform string) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO push_devices (id, user_id, session_id, token, platform, provider, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, 'fcm', $6, $6)`, uuid.Must(uuid.NewV7()), user, session, token, platform, now)
		return err
	}
	violates(device(a, sessions[0], "tok", "windows"), "push_devices_platform_valid")
	violates(device(a, sessions[0], "", "android"), "push_devices_token_length")
	require.NoError(t, device(a, sessions[0], "tok", "android"))
	violates(device(b, sessions[1], "tok", "ios"), "push_devices_token_key")

	prefs := func(start, end any) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO notification_preferences (user_id, quiet_start, quiet_end, updated_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (user_id) DO UPDATE SET quiet_start = EXCLUDED.quiet_start, quiet_end = EXCLUDED.quiet_end`, a, start, end, now)
		return err
	}
	violates(prefs("22:00", nil), "notification_preferences_quiet_pair")
	violates(prefs("22:00", "22:00"), "notification_preferences_quiet_distinct")
	require.NoError(t, prefs("22:00", "07:00"))

	var deviceID uuid.UUID
	require.NoError(t, db.GetContext(ctx, &deviceID, `SELECT id FROM push_devices WHERE token = 'tok'`))
	delivery := func(status string, finished any) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO push_deliveries (id, device_id, category, payload, status, next_attempt_at, created_at, finished_at)
			VALUES ($1, $2, 'social', '{}', $3, $4, $4, $5)`, uuid.Must(uuid.NewV7()), deviceID, status, now, finished)
		return err
	}
	violates(delivery("sent", nil), "push_deliveries_finished_pair")
	violates(delivery("pending", now), "push_deliveries_finished_pair")
	require.NoError(t, delivery("pending", nil))

	_, err = db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE id = $1`, sessions[0])
	require.NoError(t, err)
	var n int
	require.NoError(t, db.GetContext(ctx, &n, `SELECT (SELECT count(*) FROM push_devices) + (SELECT count(*) FROM push_deliveries)`))
	require.Zero(t, n, "devices and their deliveries go with the session")
}

func TestCrewConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()

	ids := make([]uuid.UUID, 3)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7())
		_, err := db.ExecContext(ctx, `INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, $3)`,
			ids[i], "+91985555555"+string(rune('0'+i)), now)
		require.NoError(t, err)
	}
	owner, a, b := ids[0], ids[1], ids[2]
	sourceID, providerID, trip := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err := db.ExecContext(ctx, `
		INSERT INTO ingest_sources (id, source_key, display_name, base_url, rights_basis, evidence_ref)
		VALUES ($1, 'crew', 'S', 'https://example.com', 'contract', 'e')`, sourceID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO providers (id, slug, name) VALUES ($1, 'crew-provider', 'P')`, providerID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO trips (id, provider_id, source_id, slug, title, destination, duration_days, duration_nights, booking_url, status)
		VALUES ($1, $2, $3, 'crew-trip', 'T', 'D', 2, 1, 'https://example.com/b', 'draft')`, trip, providerID, sourceID)
	require.NoError(t, err)
	violates := func(err error, constraint string) {
		t.Helper()
		require.Error(t, err)
		require.Contains(t, err.Error(), constraint)
	}

	crew := func(capacity int, minAge, maxAge any, depAndMonth bool) (uuid.UUID, error) {
		id := uuid.Must(uuid.NewV7())
		var month any
		if depAndMonth {
			month = "2026-12-01"
		}
		var dep any
		if depAndMonth {
			dep = uuid.Must(uuid.NewV7())
		}
		_, err := db.ExecContext(ctx, `
			INSERT INTO crews (id, trip_id, departure_id, month, start_date, end_date, name, capacity, join_policy,
			                   min_age, max_age, created_by, created_at, updated_at)
			VALUES ($1, $2, $3, $4, '2026-12-01', '2026-12-31', 'Snow crew', $5, 'request', $6, $7, $8, $9, $9)`,
			id, trip, dep, month, capacity, minAge, maxAge, owner, now)
		return id, err
	}
	_, err = crew(1, nil, nil, false)
	violates(err, "crews_capacity_range")
	_, err = crew(21, nil, nil, false)
	violates(err, "crews_capacity_range")
	_, err = crew(6, 40, 30, false)
	violates(err, "crews_age_range")
	_, err = crew(6, 17, nil, false)
	violates(err, "crews_age_range")
	_, err = crew(6, nil, nil, true)
	violates(err, "crews_date_choice")
	c, err := crew(6, 20, 40, false)
	require.NoError(t, err)

	member := func(user uuid.UUID, role string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO crew_members (id, crew_id, user_id, role, joined_at) VALUES ($1, $2, $3, $4, $5)`,
			uuid.Must(uuid.NewV7()), c, user, role, now)
		return err
	}
	require.NoError(t, member(owner, "owner"))
	violates(member(a, "owner"), "crew_members_one_owner")
	require.NoError(t, member(a, "admin"))
	violates(member(a, "member"), "crew_members_one_active")
	violates(member(b, "guest"), "crew_members_role_valid")
	_, err = db.ExecContext(ctx, `UPDATE crew_members SET left_at = $3, exit_reason = 'removed' WHERE crew_id = $1 AND user_id = $2`, c, a, now)
	require.NoError(t, err)
	require.NoError(t, member(a, "member"), "a new stint after leaving")
	_, err = db.ExecContext(ctx, `UPDATE crew_members SET left_at = $2 WHERE crew_id = $1 AND user_id = $3 AND left_at IS NULL`, c, now, a)
	violates(err, "crew_members_exit_pair")

	request := func(user uuid.UUID) error {
		_, err := db.ExecContext(ctx, `INSERT INTO crew_join_requests (id, crew_id, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4, $5)`,
			uuid.Must(uuid.NewV7()), c, user, now, now.Add(14*24*time.Hour))
		return err
	}
	require.NoError(t, request(b))
	violates(request(b), "crew_join_requests_one_pending")
	invite := func(invitee, inviter uuid.UUID) error {
		_, err := db.ExecContext(ctx, `INSERT INTO crew_invites (id, crew_id, invitee_id, inviter_id, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			uuid.Must(uuid.NewV7()), c, invitee, inviter, now, now.Add(14*24*time.Hour))
		return err
	}
	violates(invite(owner, owner), "crew_invites_not_self")
	require.NoError(t, invite(b, owner))
	violates(invite(b, a), "crew_invites_one_pending")

	_, err = db.ExecContext(ctx, `
		INSERT INTO user_reports (id, reporter_id, target_type, target_id, target_user_id, reason, created_at)
		VALUES ($1, $2, 'crew', $3, $4, 'spam', $5)`, uuid.Must(uuid.NewV7()), b, c, owner, now)
	require.NoError(t, err, "crews can be reported")

	_, err = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, b)
	require.NoError(t, err)
	var n int
	require.NoError(t, db.GetContext(ctx, &n, `
		SELECT (SELECT count(*) FROM crew_join_requests WHERE user_id = $1) + (SELECT count(*) FROM crew_invites WHERE invitee_id = $1)`, b))
	require.Zero(t, n, "requests and invites go with their user")
}

func TestNearbyConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()

	user := uuid.Must(uuid.NewV7())
	_, err := db.ExecContext(ctx, `INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, '+919844444440', $2)`, user, now)
	require.NoError(t, err)

	locate := func(cell int64) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO user_locations (user_id, h3_cell, updated_at) VALUES ($1, $2, $3)
			ON CONFLICT (user_id) DO UPDATE SET h3_cell = EXCLUDED.h3_cell`, user, cell, now)
		return err
	}
	require.Error(t, locate(0), "cell must be positive")
	require.NoError(t, locate(0x88283082a3fffff))

	settings := func(visibility string) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO nearby_settings (user_id, distance_visibility, updated_at) VALUES ($1, $2, $3)
			ON CONFLICT (user_id) DO UPDATE SET distance_visibility = EXCLUDED.distance_visibility`, user, visibility, now)
		return err
	}
	require.Error(t, settings("everywhere"), "visibility is constrained")
	require.NoError(t, settings("within_5km"))
	var discoverable bool
	require.NoError(t, db.GetContext(ctx, &discoverable, `SELECT discoverable FROM nearby_settings WHERE user_id = $1`, user))
	require.False(t, discoverable, "users are not discoverable by default")

	_, err = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, user)
	require.NoError(t, err)
	var n int
	require.NoError(t, db.GetContext(ctx, &n, `SELECT (SELECT count(*) FROM user_locations) + (SELECT count(*) FROM nearby_settings)`))
	require.Zero(t, n, "location and settings go with their user")
}

func TestSocialConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()

	ids := make([]uuid.UUID, 3)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7())
		_, err := db.ExecContext(ctx, `INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, $3)`,
			ids[i], "+91983333333"+string(rune('0'+i)), now)
		require.NoError(t, err)
	}
	a, b, c := ids[0], ids[1], ids[2]

	wave := func(sender, recipient uuid.UUID, status, note string, expires time.Time) error {
		var n any
		if note != "" {
			n = note
		}
		_, err := db.ExecContext(ctx, `
			INSERT INTO waves (id, sender_id, recipient_id, note, status, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, uuid.Must(uuid.NewV7()), sender, recipient, n, status, now, expires)
		return err
	}
	later := now.Add(14 * 24 * time.Hour)
	require.Error(t, wave(a, a, "pending", "", later), "cannot wave self")
	require.Error(t, wave(a, b, "waved", "", later), "status is constrained")
	require.Error(t, wave(a, b, "pending", strings.Repeat("x", 141), later), "note is at most 140 characters")
	require.Error(t, wave(a, b, "pending", "", now), "expiry is after creation")
	require.NoError(t, wave(a, b, "pending", "hi", later))
	require.Error(t, wave(a, b, "pending", "", later), "one pending wave per pair")
	require.Error(t, wave(b, a, "pending", "", later), "the pair index is unordered")
	require.NoError(t, wave(b, a, "declined", "", later), "only pending waves are unique")
	require.NoError(t, wave(a, c, "pending", "", later))

	connect := func(low, high uuid.UUID) error {
		_, err := db.ExecContext(ctx, `INSERT INTO connections (user_low, user_high, connected_at) VALUES ($1, $2, $3)`, low, high, now)
		return err
	}
	lo, hi := a, b
	if lo.String() > hi.String() {
		lo, hi = hi, lo
	}
	require.Error(t, connect(hi, lo), "connections are stored ordered")
	require.NoError(t, connect(lo, hi))
	require.Error(t, connect(lo, hi), "one connection per pair")

	_, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, b)
	require.NoError(t, err)
	var n int
	require.NoError(t, db.GetContext(ctx, &n, `SELECT (SELECT count(*) FROM waves WHERE $1 IN (sender_id, recipient_id)) + (SELECT count(*) FROM connections)`, b))
	require.Zero(t, n, "waves and connections go with their users")
}

func TestMatchingConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()

	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for i, id := range []uuid.UUID{a, b} {
		_, err := db.ExecContext(ctx, `INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, $3)`,
			id, "+91982222222"+string(rune('0'+i)), now)
		require.NoError(t, err)
	}
	sourceID, providerID, tripID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err := db.ExecContext(ctx, `
		INSERT INTO ingest_sources (id, source_key, display_name, base_url, rights_basis, evidence_ref)
		VALUES ($1, 'match', 'S', 'https://example.com', 'contract', 'e')`, sourceID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO providers (id, slug, name) VALUES ($1, 'match-provider', 'P')`, providerID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO trips (id, provider_id, source_id, slug, title, destination, duration_days, duration_nights, booking_url, status)
		VALUES ($1, $2, $3, 'match-trip', 'T', 'D', 2, 1, 'https://example.com/b', 'draft')`, tripID, providerID, sourceID)
	require.NoError(t, err)

	plan := func(user uuid.UUID, month, start, end, stage string) error {
		var m any
		if month != "" {
			m = month
		}
		_, err := db.ExecContext(ctx, `
			INSERT INTO trip_plans (id, user_id, trip_id, month, start_date, end_date, stage, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`, uuid.Must(uuid.NewV7()), user, tripID, m, start, end, stage, now)
		return err
	}
	require.Error(t, plan(a, "", "2027-01-10", "2027-01-12", "maybe"), "stage is interested or booked")
	require.Error(t, plan(a, "", "2027-01-10", "2027-01-09", "booked"), "end before start")
	require.Error(t, plan(a, "2027-01-15", "2027-01-15", "2027-01-31", "booked"), "month is the first day")
	require.NoError(t, plan(a, "2027-01-01", "2027-01-01", "2027-01-31", "interested"))
	require.Error(t, plan(a, "", "2027-01-10", "2027-01-12", "booked"), "one plan per user and trip")

	block := func(blocker, blocked uuid.UUID) error {
		_, err := db.ExecContext(ctx, `INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, $3)`, blocker, blocked, now)
		return err
	}
	require.Error(t, block(a, a), "cannot block self")
	require.NoError(t, block(a, b))
	require.NoError(t, block(b, a), "blocks are directional rows")

	report := func(status string, resolved any) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO user_reports (id, reporter_id, target_type, target_id, target_user_id, reason, status, resolved_at, created_at)
			VALUES ($1, $2, 'user', $3, $3, 'spam', $4, $5, $6)`, uuid.Must(uuid.NewV7()), a, b, status, resolved, now)
		return err
	}
	require.Error(t, report("open", now), "open reports have no resolution time")
	require.Error(t, report("dismissed", nil), "resolved reports need a resolution time")
	require.NoError(t, report("open", nil))
	require.Error(t, report("open", nil), "one open report per reporter and target")
	require.NoError(t, report("dismissed", now), "resolved duplicates are allowed")

	_, err = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, b)
	require.NoError(t, err)
	var n int
	require.NoError(t, db.GetContext(ctx, &n, `SELECT (SELECT count(*) FROM user_blocks) + (SELECT count(*) FROM user_reports)`))
	require.Zero(t, n, "blocks and reports go with their users")
}

func TestDiscoveryConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()
	now := time.Now().UTC()

	userID := uuid.Must(uuid.NewV7())
	_, err := db.ExecContext(ctx, `INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, '+919811111111', $2)`, userID, now)
	require.NoError(t, err)
	sourceID, providerID, tripID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err = db.ExecContext(ctx, `
		INSERT INTO ingest_sources (id, source_key, display_name, base_url, rights_basis, evidence_ref)
		VALUES ($1, 'disc', 'S', 'https://example.com', 'contract', 'e')`, sourceID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO providers (id, slug, name) VALUES ($1, 'disc-provider', 'P')`, providerID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO trips (id, provider_id, source_id, slug, title, destination, duration_days, duration_nights, booking_url, status)
		VALUES ($1, $2, $3, 'disc-trip', 'T', 'D', 2, 1, 'https://example.com/b', 'draft')`, tripID, providerID, sourceID)
	require.NoError(t, err)

	swipe := func(action string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO trip_swipes (user_id, trip_id, action, swiped_at) VALUES ($1, $2, $3, $4)`,
			userID, tripID, action, now)
		return err
	}
	require.Error(t, swipe("like"), "only skip, maybe and interested are valid")
	require.NoError(t, swipe("interested"))
	require.Error(t, swipe("skip"), "one current action per user and trip")

	_, err = db.ExecContext(ctx, `INSERT INTO saved_trips (user_id, trip_id, saved_at) VALUES ($1, $2, $3)`, userID, tripID, now)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM trips WHERE id = $1`, tripID)
	require.NoError(t, err)
	var n int
	require.NoError(t, db.GetContext(ctx, &n, `SELECT (SELECT count(*) FROM trip_swipes) + (SELECT count(*) FROM saved_trips)`))
	require.Zero(t, n, "swipes and saves go with their trip")
}

func TestCatalogueConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()

	insertSource := func(basis string, autoPublish bool) (uuid.UUID, error) {
		id := uuid.Must(uuid.NewV7())
		_, err := db.ExecContext(ctx, `
			INSERT INTO ingest_sources (id, source_key, display_name, base_url, rights_basis, auto_publish, evidence_ref)
			VALUES ($1, $2, 'S', 'https://example.com', $3, $4, 'e')`,
			id, "s_"+strings.ReplaceAll(id.String()[:8], "-", ""), basis, autoPublish)
		return id, err
	}
	_, err := insertSource("research_only", true)
	require.Error(t, err, "research_only sources can never auto-publish")
	sourceID, err := insertSource("contract", true)
	require.NoError(t, err)

	providerID := uuid.Must(uuid.NewV7())
	_, err = db.ExecContext(ctx, `INSERT INTO providers (id, slug, name) VALUES ($1, 'acme', 'Acme')`, providerID)
	require.NoError(t, err)

	insertTrip := func(bookingURL, status string, publishedAt *time.Time) error {
		id := uuid.Must(uuid.NewV7())
		_, err := db.ExecContext(ctx, `
			INSERT INTO trips (id, provider_id, source_id, slug, title, destination, country_code, duration_days,
			    duration_nights, booking_url, status, published_at)
			VALUES ($1, $2, $3, $4, 'T', 'D', 'IN', 2, 1, $5, $6, $7)`,
			id, providerID, sourceID, "t-"+id.String(), bookingURL, status, publishedAt)
		return err
	}
	now := time.Now()
	require.NoError(t, insertTrip("https://example.com/book", "published", &now))
	require.Error(t, insertTrip("http://example.com/book", "draft", nil), "booking links must be https")
	require.Error(t, insertTrip("https://example.com/book", "published", nil), "published trips need published_at")
	require.Error(t, insertTrip("https://example.com/book", "live", nil))
}

func TestMigrationsResetUp(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()

	require.NoError(t, migrations.RunWithDB(ctx, db.DB, "reset"), "every down migration runs cleanly")
	require.NoError(t, migrations.RunWithDB(ctx, db.DB, "up"))
}

func TestSchemaConstraints(t *testing.T) {
	db := dbtest.Open(t)
	ctx := context.Background()

	now := time.Now().UTC()
	insertUser := func(id uuid.UUID, phone string) error {
		_, err := db.ExecContext(ctx,
			`INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, $3)`, id, phone, now)
		return err
	}

	userID := uuid.Must(uuid.NewV7())
	require.NoError(t, insertUser(userID, "+919876543210"))

	t.Run("duplicate active phone rejected", func(t *testing.T) {
		require.Error(t, insertUser(uuid.Must(uuid.NewV7()), "+919876543210"))
	})

	t.Run("soft-deleted phone can be reused", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, userID)
		require.NoError(t, err)
		require.NoError(t, insertUser(uuid.Must(uuid.NewV7()), "+919876543210"))
	})

	t.Run("non E.164 phone rejected", func(t *testing.T) {
		require.Error(t, insertUser(uuid.Must(uuid.NewV7()), "9876543210"))
	})

	t.Run("one unused refresh token per session", func(t *testing.T) {
		owner := uuid.Must(uuid.NewV7())
		require.NoError(t, insertUser(owner, "+919000000001"))
		sessionID := uuid.Must(uuid.NewV7())
		_, err := db.ExecContext(ctx,
			`INSERT INTO auth_sessions (id, user_id, expires_at) VALUES ($1, $2, $3)`,
			sessionID, owner, now.Add(time.Hour))
		require.NoError(t, err)

		insertToken := func(hash string) error {
			_, err := db.ExecContext(ctx,
				`INSERT INTO refresh_tokens (id, session_id, token_hash, expires_at) VALUES ($1, $2, $3, $4)`,
				uuid.Must(uuid.NewV7()), sessionID, hash, now.Add(time.Hour))
			return err
		}
		require.NoError(t, insertToken("hash-a"))
		require.Error(t, insertToken("hash-b"), "second unused token must violate partial unique index")
		require.Error(t, insertToken("hash-a"), "duplicate hash must violate unique constraint")
	})

	t.Run("revoked_at and revoke_reason must be set together", func(t *testing.T) {
		owner := uuid.Must(uuid.NewV7())
		require.NoError(t, insertUser(owner, "+919000000002"))
		_, err := db.ExecContext(ctx,
			`INSERT INTO auth_sessions (id, user_id, expires_at, revoked_at) VALUES ($1, $2, $3, now())`,
			uuid.Must(uuid.NewV7()), owner, now.Add(time.Hour))
		require.Error(t, err)
	})

	t.Run("otp attempts cannot exceed max", func(t *testing.T) {
		_, err := db.ExecContext(ctx,
			`INSERT INTO otp_challenges (id, phone_e164, code_hash, attempts, max_attempts, expires_at, resend_after)
			 VALUES ($1, '+919876543210', 'h', 6, 5, $2, $2)`,
			uuid.Must(uuid.NewV7()), now)
		require.Error(t, err)
	})
}
