package discovery

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
)

// Cursors are opaque, bound to the caller, and carry a keyset position. The
// feed cursor also pins the ranking snapshot and the travel profile version so
// later pages continue the same ordering.
const cursorVersion = 1

var (
	errCursorInvalid = errors.New("discovery: cursor invalid")
	errCursorStale   = errors.New("discovery: cursor stale")
)

func ownerTag(userID uuid.UUID) string {
	sum := sha256.Sum256([]byte("cursor:" + userID.String()))
	return hex.EncodeToString(sum[:8])
}

type feedCursor struct {
	Version  int       `json:"v"`
	Owner    string    `json:"u"`
	Profile  int64     `json:"p"`
	Snapshot int64     `json:"t"`
	Score    float64   `json:"s"`
	ID       uuid.UUID `json:"id"`
}

func encodeFeedCursor(c feedCursor) string {
	c.Version = cursorVersion
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data)
}

// decodeFeedCursor returns errCursorInvalid for malformed or foreign cursors
// and errCursorStale when the profile changed or the snapshot is too old.
func decodeFeedCursor(raw string, userID uuid.UUID, profileVersion int64, now time.Time) (feedCursor, error) {
	var c feedCursor
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, &c) != nil {
		return feedCursor{}, errCursorInvalid
	}
	if c.Version != cursorVersion || c.Owner != ownerTag(userID) || c.ID == uuid.Nil ||
		math.IsNaN(c.Score) || math.IsInf(c.Score, 0) || c.Snapshot <= 0 {
		return feedCursor{}, errCursorInvalid
	}
	if c.Profile != profileVersion || now.Sub(time.Unix(c.Snapshot, 0)) > feedCursorMaxAge {
		return feedCursor{}, errCursorStale
	}
	return c, nil
}

type savedCursor struct {
	Version int       `json:"v"`
	Owner   string    `json:"u"`
	SavedAt int64     `json:"at"`
	ID      uuid.UUID `json:"id"`
}

type savedPosition struct {
	SavedAt time.Time
	ID      uuid.UUID
}

func encodeSavedCursor(userID uuid.UUID, last savedRow) string {
	data, _ := json.Marshal(savedCursor{Version: cursorVersion, Owner: ownerTag(userID), SavedAt: last.SavedAt.UnixMicro(), ID: last.TripID})
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeSavedCursor(raw string, userID uuid.UUID) (*savedPosition, error) {
	if raw == "" {
		return nil, nil
	}
	var c savedCursor
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, &c) != nil {
		return nil, errCursorInvalid
	}
	if c.Version != cursorVersion || c.Owner != ownerTag(userID) || c.ID == uuid.Nil {
		return nil, errCursorInvalid
	}
	return &savedPosition{SavedAt: time.UnixMicro(c.SavedAt), ID: c.ID}, nil
}
