package attribution

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Theme is a dashboard theme. Each has its own panel color, so a member
// has a color per theme.
type Theme string

// A Light color also reads on the dark panel: a client that knows only one
// of a member's colors shows it on both themes.
const (
	Dark  Theme = "dark"
	Light Theme = "light"
)

// Themes lists every theme a member has a color for.
var Themes = []Theme{Dark, Light}

// MinDistance is the OKLab distance Assign keeps between members' colors
// whenever some option clears it.
const MinDistance = 0.1

// minContrast is the WCAG contrast every drawn color has on its theme's
// panel, and a Light one on the dark panel too.
const minContrast = 3

// panels are the dashboard's --canvas colors in web/src/index.css.
var panels = map[Theme]string{Dark: "#181825", Light: "#eff1f5"}

// A tier is one shade a color may take: its OKLCH lightness and chroma,
// and what choosing it costs.
type tier struct{ l, c, cost float64 }

// Only a narrow band of lightness reads on both panels, so the outer Light
// tiers start beyond it to land on its edges, and every Light tier takes
// as much chroma as the gamut allows, which keeps thirteen members apart.
var tiers = map[Theme][]tier{
	Dark:  {{0.74, 0.16, 0}, {0.84, 0.13, 0.9}, {0.63, 0.17, 1}},
	Light: {{0.56, 0.4, 0}, {0.45, 0.4, 0.9}, {0.7, 0.4, 1}},
}

const (
	maxCandidates = 5
	hueStep       = 3
	nearHue       = 45
	softDistance  = 0.15
)

// Candidate is a hue a member's color may take, in OKLCH degrees, and its
// weight: the share of the member's picture it covers.
type Candidate struct{ Hue, Weight float64 }

// MemberInput is one member, in join order. With no Candidates the hue
// comes from a hash of ID. A valid Fixed color is kept as it is and every
// other member avoids it.
type MemberInput struct {
	ID         string
	Candidates []Candidate
	Fixed      string
}

type lab [3]float64

func toLinear(channel float64) float64 {
	v := channel / 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func toGamma(v float64) float64 {
	if v <= 0.0031308 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

func rgbToOklab(r, g, b float64) lab {
	lr, lg, lb := toLinear(r), toLinear(g), toLinear(b)
	l := math.Cbrt(0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb)
	m := math.Cbrt(0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb)
	s := math.Cbrt(0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb)
	return lab{0.2104542553*l + 0.793617785*m - 0.0040720468*s, 1.9779984951*l - 2.428592205*m + 0.4505937099*s, 0.0259040371*l + 0.7827717662*m - 0.808675766*s}
}

func oklchToLinear(L, C, hue float64) [3]float64 {
	a := C * math.Cos(hue*math.Pi/180)
	b := C * math.Sin(hue*math.Pi/180)
	l := L + 0.3963377774*a + 0.2158037573*b
	m := L - 0.1055613458*a - 0.0638541728*b
	s := L - 0.0894841775*a - 1.291485548*b
	l, m, s = l*l*l, m*m*m, s*s*s
	return [3]float64{4.0767416621*l - 3.3077115913*m + 0.2309699292*s, -1.2684380046*l + 2.6097574011*m - 0.3413193965*s, -0.0041960863*l - 0.7034186147*m + 1.707614701*s}
}

func inGamut(rgb [3]float64) bool {
	for _, v := range rgb {
		if v < -1e-4 || v > 1+1e-4 {
			return false
		}
	}
	return true
}

func maxChroma(L, hue float64) float64 {
	low, high := 0.0, 0.4
	for range 24 {
		mid := (low + high) / 2
		if inGamut(oklchToLinear(L, mid, hue)) {
			low = mid
		} else {
			high = mid
		}
	}
	return low
}

func oklchToHex(L, C, hue float64) string {
	rgb := oklchToLinear(L, C, hue)
	hex := "#"
	for _, v := range rgb {
		hex += fmt.Sprintf("%02x", int(math.Round(toGamma(min(1, max(0, v)))*255)))
	}
	return hex
}

// hexToRgb reads a #rrggbb color; anything else reads as black.
func hexToRgb(hex string) [3]float64 {
	v, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 24)
	return [3]float64{float64(v >> 16), float64(v >> 8 & 0xff), float64(v & 0xff)}
}

func hexToOklab(hex string) lab {
	rgb := hexToRgb(hex)
	return rgbToOklab(rgb[0], rgb[1], rgb[2])
}

func luminance(hex string) float64 {
	rgb := hexToRgb(hex)
	return 0.2126*toLinear(rgb[0]) + 0.7152*toLinear(rgb[1]) + 0.0722*toLinear(rgb[2])
}

func contrast(a, b string) float64 {
	hi, lo := luminance(a), luminance(b)
	if lo > hi {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func distance(a, b lab) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
}

// Distance is how far apart two #rrggbb colors are in OKLab.
func Distance(a, b string) float64 { return distance(hexToOklab(a), hexToOklab(b)) }

func hashHue(id string) float64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return float64(h.Sum32() % 360)
}

// paint draws hue in tier t, made darker on the light theme until it reads
// at minContrast on the light panel, then lighter until it reads on the
// dark panel.
func paint(theme Theme, t tier, hue float64) string {
	L := t.l
	hex := oklchToHex(L, min(t.c, maxChroma(L, hue)), hue)
	nudge := func(panel string, step float64) {
		for contrast(hex, panel) < minContrast && L > 0.05 && L < 0.98 {
			L += step
			hex = oklchToHex(L, min(t.c, maxChroma(L, hue)), hue)
		}
	}
	if theme == Light {
		nudge(panels[Light], -0.01)
	}
	nudge(panels[Dark], 0.01)
	return hex
}

func shiftCost(shift int, hashed bool) float64 {
	size := math.Abs(float64(shift))
	switch {
	case hashed:
		return 0.3 * size / 180
	case shift == 0:
		return 0
	case size > nearHue:
		return 0.25 + 0.45*size/nearHue + 1.5
	default:
		return 0.25 + 0.45*size/nearHue
	}
}

// Assign draws each member's color for theme, in order, as #rrggbb
// readable on the theme's panel, and a Light one on the dark panel too.
// Every option (each candidate hue, shifted in 3 degree steps, in each
// tier's shade) costs how much less of the picture its candidate covers
// than the top one, how far it shifts the hue, its shade, and how close it
// sits to a color already taken. The cheapest option at least MinDistance
// from every taken color wins, or the farthest when none is. A member's
// color depends only on the members before it and the fixed ones.
func Assign(members []MemberInput, theme Theme) []string {
	type swatch struct {
		hex string
		lab lab
	}
	shades := tiers[theme]
	cache := map[[2]int]swatch{}
	paintAt := func(t, hue int) swatch {
		key := [2]int{t, hue}
		hit, ok := cache[key]
		if !ok {
			hex := paint(theme, shades[t], float64(hue))
			hit = swatch{hex, hexToOklab(hex)}
			cache[key] = hit
		}
		return hit
	}
	colors := make([]string, len(members))
	var taken []lab
	for i, m := range members {
		if hex, err := Normalize(m.Fixed); err == nil {
			colors[i] = hex
			taken = append(taken, hexToOklab(hex))
		}
	}
	shifts := []int{0}
	for s := hueStep; s <= 180; s += hueStep {
		shifts = append(shifts, s, -s)
	}
	for i, m := range members {
		if colors[i] != "" {
			continue
		}
		hashed := len(m.Candidates) == 0
		candidates := []Candidate{{Hue: hashHue(m.ID), Weight: 1}}
		if !hashed {
			candidates = slices.Clone(m.Candidates)
			slices.SortStableFunc(candidates, func(p, q Candidate) int { return cmp.Compare(q.Weight, p.Weight) })
			candidates = candidates[:min(len(candidates), maxCandidates)]
		}
		top := candidates[0].Weight
		var best struct {
			swatch
			near, cost float64
			set        bool
		}
		for _, candidate := range candidates {
			for t := range shades {
				for _, shift := range shifts {
					hue := ((int(math.Round(candidate.Hue))+shift)%360 + 360) % 360
					s := paintAt(t, hue)
					near := math.Inf(1)
					for _, other := range taken {
						near = min(near, distance(s.lab, other))
					}
					cost := 1 - candidate.Weight/top + shiftCost(shift, hashed) + shades[t].cost
					if near < softDistance {
						cost += 0.4 * (softDistance - near) / softDistance
					}
					clears := near >= MinDistance
					better := !best.set ||
						(clears && best.near < MinDistance) ||
						(clears && best.near >= MinDistance && cost < best.cost) ||
						(!clears && best.near < MinDistance && (near > best.near || (near == best.near && cost < best.cost)))
					if better {
						best.swatch, best.near, best.cost, best.set = s, near, cost, true
					}
				}
			}
		}
		taken = append(taken, best.lab)
		colors[i] = best.hex
	}
	return colors
}
