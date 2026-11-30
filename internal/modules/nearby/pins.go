package nearby

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/uber/h3-go/v4"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
)

const (
	minPinOffsetM = 100.0
	maxPinOffsetM = 500.0
	earthRadiusM  = 6371008.8
)

// Pinner places map pins at a per-user, per-day (IST) offset from the cell
// centre, keyed by a server secret so clients cannot undo it.
type Pinner struct {
	key []byte
}

// NewPinner uses secret as the HMAC key; an empty secret means a random key
// for the life of the process (pins then move on restart).
func NewPinner(secret string) *Pinner {
	if secret != "" {
		return &Pinner{key: []byte(secret)}
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &Pinner{key: key}
}

// Pin returns the fuzzed coordinates for the user's cell on the IST day of now.
func (p *Pinner) Pin(userID uuid.UUID, cell int64, now time.Time) (lat, lng float64, err error) {
	center, err := cellCenter(cell)
	if err != nil {
		return 0, 0, err
	}
	mac := hmac.New(sha256.New, p.key)
	mac.Write(userID[:])
	mac.Write([]byte(now.In(catalog.IST).Format(time.DateOnly)))
	sum := mac.Sum(nil)
	unit := func(b []byte) float64 { return float64(binary.BigEndian.Uint64(b)>>11) / (1 << 53) }

	bearing := unit(sum[0:8]) * 2 * math.Pi
	dist := minPinOffsetM + unit(sum[8:16])*(maxPinOffsetM-minPinOffsetM)
	lat, lng = offset(center, bearing, dist)
	return lat, lng, nil
}

// offset moves from origin by distM metres along bearing (radians from north).
func offset(origin h3.LatLng, bearing, distM float64) (float64, float64) {
	lat1, lng1 := origin.Lat*math.Pi/180, origin.Lng*math.Pi/180
	ang := distM / earthRadiusM
	lat2 := math.Asin(math.Sin(lat1)*math.Cos(ang) + math.Cos(lat1)*math.Sin(ang)*math.Cos(bearing))
	lng2 := lng1 + math.Atan2(math.Sin(bearing)*math.Sin(ang)*math.Cos(lat1), math.Cos(ang)-math.Sin(lat1)*math.Sin(lat2))
	lngDeg := math.Mod(lng2*180/math.Pi+540, 360) - 180
	return lat2 * 180 / math.Pi, lngDeg
}
