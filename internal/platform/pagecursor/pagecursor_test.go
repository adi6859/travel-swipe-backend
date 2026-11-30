package pagecursor

import (
	"testing"

	"github.com/stretchr/testify/require"
)

type pos struct {
	At int64  `json:"at"`
	ID string `json:"id"`
}

func TestRoundTripAndScope(t *testing.T) {
	scope := Scope("user-1", "trip-9", "women_only=false")
	raw := Encode(scope, pos{At: 42, ID: "x"})

	var got pos
	ok, err := Decode(raw, scope, &got)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, pos{At: 42, ID: "x"}, got)

	_, err = Decode(raw, Scope("user-2", "trip-9", "women_only=false"), &got)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = Decode(raw, Scope("user-1", "trip-8", "women_only=false"), &got)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = Decode("%%%", scope, &got)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = Decode(raw[:len(raw)-3], scope, &got)
	require.ErrorIs(t, err, ErrInvalid)

	ok, err = Decode("", scope, &got)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestScopePartsAreDelimited(t *testing.T) {
	require.NotEqual(t, Scope("ab", "c"), Scope("a", "bc"))
}
