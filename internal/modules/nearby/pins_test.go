package nearby

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uber/h3-go/v4"
)

func TestPinsAreStableDailyAndBounded(t *testing.T) {
	t.Parallel()

	p := NewPinner("pin-secret-0123456789abcdef0123456789")
	cell, err := toCell(sankriLat, sankriLng)
	require.NoError(t, err)
	center, err := cellCenter(cell)
	require.NoError(t, err)
	morning := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)  // 08:30 IST
	evening := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC) // 22:30 IST
	nextDay := time.Date(2026, 12, 1, 19, 0, 0, 0, time.UTC) // 00:30 IST on the 2nd

	seen := map[[2]float64]bool{}
	for i := 0; i < 200; i++ {
		u := uuid.New()
		lat, lng, err := p.Pin(u, cell, morning)
		require.NoError(t, err)
		lat2, lng2, err := p.Pin(u, cell, evening)
		require.NoError(t, err)
		require.Equal(t, [2]float64{lat, lng}, [2]float64{lat2, lng2}, "same IST day, same pin")

		d := h3.GreatCircleDistanceKm(center, h3.NewLatLng(lat, lng)) * 1000
		require.GreaterOrEqual(t, d, minPinOffsetM-1, "never on the cell centre")
		require.LessOrEqual(t, d, maxPinOffsetM+1, "within 500 m")
		require.NotEqual(t, sankriLat, lat)

		lat3, lng3, err := p.Pin(u, cell, nextDay)
		require.NoError(t, err)
		require.NotEqual(t, [2]float64{lat, lng}, [2]float64{lat3, lng3}, "pins move each day")
		seen[[2]float64{lat, lng}] = true
	}
	require.Len(t, seen, 200, "each user gets their own offset")

	u := uuid.New()
	a, b, err := p.Pin(u, cell, morning)
	require.NoError(t, err)
	c, d, err := NewPinner("another-secret-0123456789abcdef012345").Pin(u, cell, morning)
	require.NoError(t, err)
	require.NotEqual(t, [2]float64{a, b}, [2]float64{c, d}, "the offset depends on the server secret")

	_, _, err = p.Pin(u, 12345, morning)
	require.ErrorIs(t, err, errBadCell)
}
