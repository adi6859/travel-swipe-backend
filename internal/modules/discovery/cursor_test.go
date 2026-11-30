package discovery

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestFeedCursorRoundTripAndBinding(t *testing.T) {
	user, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	now := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	raw := encodeFeedCursor(feedCursor{Owner: ownerTag(user), Profile: 42, Snapshot: now.Unix(), Score: 0.6123456789, ID: uuid.MustParse(idA)})

	c, err := decodeFeedCursor(raw, user, 42, now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, 0.6123456789, c.Score)
	require.Equal(t, uuid.MustParse(idA), c.ID)

	_, err = decodeFeedCursor(raw, other, 42, now)
	require.ErrorIs(t, err, errCursorInvalid, "another user's cursor")
	_, err = decodeFeedCursor(raw, user, 43, now)
	require.ErrorIs(t, err, errCursorStale, "profile changed")
	_, err = decodeFeedCursor(raw, user, 42, now.Add(25*time.Hour))
	require.ErrorIs(t, err, errCursorStale, "older than 24 hours")
	_, err = decodeFeedCursor("not-a-cursor", user, 42, now)
	require.ErrorIs(t, err, errCursorInvalid)
	_, err = decodeFeedCursor(raw[:len(raw)-2]+"xx", user, 42, now)
	require.Error(t, err, "tampered")
}

func TestSavedCursorBinding(t *testing.T) {
	user := uuid.Must(uuid.NewV7())
	at := time.Date(2026, 10, 1, 10, 0, 0, 123456000, time.UTC)
	raw := encodeSavedCursor(user, savedRow{TripID: uuid.MustParse(idB), SavedAt: at})

	pos, err := decodeSavedCursor(raw, user)
	require.NoError(t, err)
	require.True(t, pos.SavedAt.Equal(at), "microsecond precision survives")

	_, err = decodeSavedCursor(raw, uuid.Must(uuid.NewV7()))
	require.ErrorIs(t, err, errCursorInvalid)
	pos, err = decodeSavedCursor("", user)
	require.NoError(t, err)
	require.Nil(t, pos)
}
