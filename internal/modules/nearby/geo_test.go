package nearby

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uber/h3-go/v4"
)

var indiaPoints = map[string][2]float64{
	"Delhi":       {28.6139, 77.2090},
	"Mumbai":      {19.0760, 72.8777},
	"Leh":         {34.1526, 77.5771},
	"Kanyakumari": {8.0883, 77.5385},
	"Guwahati":    {26.1445, 91.7362},
	"Port Blair":  {11.6234, 92.7265},
}

func TestCellIsCoarseAndValid(t *testing.T) {
	t.Parallel()

	cell, err := toCell(28.6139, 77.2090)
	require.NoError(t, err)
	require.True(t, validCell(cell))
	near, err := toCell(28.6140, 77.2091)
	require.NoError(t, err)
	require.Equal(t, cell, near, "points ~15 m apart share a cell")

	center, err := cellCenter(cell)
	require.NoError(t, err)
	require.Less(t, h3.GreatCircleDistanceKm(center, h3.NewLatLng(28.6139, 77.2090)), 0.6, "centre is within the ~1 km cell")

	coarser, err := h3.LatLngToCell(h3.NewLatLng(28.6139, 77.2090), 7)
	require.NoError(t, err)
	require.False(t, validCell(int64(coarser)), "only resolution 8 is accepted")
	require.False(t, validCell(0))
	require.False(t, validCell(12345))
	_, err = diskCells(12345, 5)
	require.ErrorIs(t, err, errBadCell)
}

func TestDiskCoversRadius(t *testing.T) {
	t.Parallel()

	for name, p := range indiaPoints {
		cell, err := toCell(p[0], p[1])
		require.NoError(t, err)
		for _, radius := range []int{2, 5, 10, 20} {
			inner, err := diskCells(cell, radius)
			require.NoError(t, err)
			outer, err := h3.GridDisk(h3.Cell(cell), ringsFor(radius)+1)
			require.NoError(t, err)

			in := make(map[int64]bool, len(inner))
			for _, c := range inner {
				in[c] = true
			}
			for _, c := range outer {
				if in[int64(c)] {
					continue
				}
				d, err := distanceKm(cell, int64(c))
				require.NoError(t, err)
				require.Greater(t, d, float64(radius), "%s r=%d: a cell outside the disk is within the radius", name, radius)
			}
		}
	}

	cell, err := toCell(28.6139, 77.2090)
	require.NoError(t, err)
	disk, err := diskCells(cell, 20)
	require.NoError(t, err)
	require.Less(t, len(disk), 5000, "20 km disk stays a small array")
}

func TestDisplayKm(t *testing.T) {
	t.Parallel()

	require.Equal(t, 1, displayKm(0), "same cell shows 1 km")
	require.Equal(t, 1, displayKm(1.4))
	require.Equal(t, 2, displayKm(1.5))
	require.Equal(t, 20, displayKm(19.8))

	a, err := toCell(28.6139, 77.2090)
	require.NoError(t, err)
	d, err := distanceKm(a, a)
	require.NoError(t, err)
	require.Zero(t, d)
}
