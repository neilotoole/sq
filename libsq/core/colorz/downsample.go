package colorz

import (
	"math"
	"sync"
)

// grayChroma is the OKLab chroma below which a color counts as a near-gray.
// Near-grays are matched only against the neutral entries of the 256-color
// palette (the gray ramp and the cube's diagonal), so a slightly tinted gray
// doesn't become a visibly tinted cube color.
const grayChroma = 0.025

type oklab struct{ l, a, b float64 }

type paletteEntry struct {
	lab     oklab
	n       uint8
	neutral bool
}

var palette256 = sync.OnceValue(func() []paletteEntry {
	levels := [6]uint8{0, 95, 135, 175, 215, 255}
	entries := make([]paletteEntry, 0, 240)
	for i := range 216 {
		r, g, b := levels[i/36], levels[(i/6)%6], levels[i%6]
		entries = append(entries, paletteEntry{
			lab:     toOKLab(r, g, b),
			n:       uint8(16 + i),
			neutral: r == g && g == b,
		})
	}
	for i := range 24 {
		v := uint8(8 + 10*i)
		entries = append(entries, paletteEntry{
			lab:     toOKLab(v, v, v),
			n:       uint8(232 + i),
			neutral: true,
		})
	}
	return entries
})

// Downsample256 returns the 256-color index (16-255) nearest to r, g, b,
// using xterm's conventional values for the indexes and perceptual distance
// in OKLab. Near-grays are matched only against neutral entries.
func Downsample256(r, g, b uint8) uint8 {
	target := toOKLab(r, g, b)
	gray := math.Hypot(target.a, target.b) < grayChroma

	best, bestDist := uint8(16), math.MaxFloat64
	for _, e := range palette256() {
		if gray && !e.neutral {
			continue
		}
		dl, da, db := target.l-e.lab.l, target.a-e.lab.a, target.b-e.lab.b
		if d := dl*dl + da*da + db*db; d < bestDist {
			best, bestDist = e.n, d
		}
	}
	return best
}

func linearize(c uint8) float64 {
	v := float64(c) / 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// toOKLab converts sRGB to OKLab (Björn Ottosson's matrices).
func toOKLab(r8, g8, b8 uint8) oklab {
	r, g, b := linearize(r8), linearize(g8), linearize(b8)

	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)

	return oklab{
		l: 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		a: 1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		b: 0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}
