// Package pagecursor encodes opaque keyset cursors bound to a scope (the
// caller plus anything else the page depends on, such as a trip or filters).
// A cursor decoded under a different scope is rejected. Cursors are not
// secret; binding only stops one caller's cursor from steering another query.
package pagecursor

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

const version = 1

var ErrInvalid = errors.New("pagecursor: invalid cursor")

type envelope struct {
	Version int             `json:"v"`
	Scope   string          `json:"s"`
	Pos     json.RawMessage `json:"p"`
}

// Scope joins the parts that a cursor must match into a short tag.
func Scope(parts ...string) string {
	sum := sha256.Sum256([]byte("cursor:" + strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:8])
}

// Encode returns the cursor for pos under scope.
func Encode(scope string, pos any) string {
	p, _ := json.Marshal(pos)
	data, _ := json.Marshal(envelope{Version: version, Scope: scope, Pos: p})
	return base64.RawURLEncoding.EncodeToString(data)
}

// Decode fills pos from raw. It returns false for an empty cursor and
// ErrInvalid for malformed cursors or a scope mismatch.
func Decode(raw, scope string, pos any) (bool, error) {
	if raw == "" {
		return false, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return false, ErrInvalid
	}
	var env envelope
	if json.Unmarshal(data, &env) != nil || env.Version != version || env.Scope != scope || len(env.Pos) == 0 {
		return false, ErrInvalid
	}
	if json.Unmarshal(env.Pos, pos) != nil {
		return false, ErrInvalid
	}
	return true, nil
}
