package nearby

import (
	"errors"
	"math"

	"github.com/uber/h3-go/v4"
)

// cellResolution is H3 resolution 8: hexagons of about 0.74 km², roughly 1 km across.
const cellResolution = 8

// minCellSpacingKm is a lower bound on the distance between the centres of
// adjacent resolution-8 cells (about 0.8 km on average), so that a disk of
// ceil(radius/spacing) rings covers every cell centre within the radius.
const minCellSpacingKm = 0.6

var errBadCell = errors.New("nearby: invalid cell")

// toCell returns the resolution-8 cell containing the point. Callers validate
// the coordinate ranges first.
func toCell(lat, lng float64) (int64, error) {
	c, err := h3.LatLngToCell(h3.NewLatLng(lat, lng), cellResolution)
	if err != nil {
		return 0, err
	}
	return int64(c), nil
}

func validCell(cell int64) bool {
	c := h3.Cell(cell)
	return c.IsValid() && c.Resolution() == cellResolution
}

func cellCenter(cell int64) (h3.LatLng, error) {
	if !validCell(cell) {
		return h3.LatLng{}, errBadCell
	}
	return h3.CellToLatLng(h3.Cell(cell))
}

// ringsFor is the grid distance that covers radiusKm around a cell.
func ringsFor(radiusKm int) int {
	return int(math.Ceil(float64(radiusKm)/minCellSpacingKm)) + 1
}

// diskCells returns every cell whose centre can lie within radiusKm of the
// centre of cell.
func diskCells(cell int64, radiusKm int) ([]int64, error) {
	if !validCell(cell) {
		return nil, errBadCell
	}
	disk, err := h3.GridDisk(h3.Cell(cell), ringsFor(radiusKm))
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(disk))
	for _, c := range disk {
		if c != 0 {
			out = append(out, int64(c))
		}
	}
	return out, nil
}

// distanceKm is the great-circle distance between two cell centres.
func distanceKm(a, b int64) (float64, error) {
	ca, err := cellCenter(a)
	if err != nil {
		return 0, err
	}
	cb, err := cellCenter(b)
	if err != nil {
		return 0, err
	}
	return h3.GreatCircleDistanceKm(ca, cb), nil
}

// displayKm rounds a distance to whole kilometres, never below 1.
func displayKm(d float64) int {
	return max(1, int(math.Round(d)))
}
