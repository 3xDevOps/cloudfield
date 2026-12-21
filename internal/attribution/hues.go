package attribution

import (
	"cmp"
	"image"
	"math"
	"slices"

	"golang.org/x/image/draw"
)

const (
	hueBins   = 36
	minWeight = 0.02
	// shrunk is the side, in pixels, a picture is shrunk to before its
	// hues are read.
	shrunk = 32
)

// Hues are the candidate hues of a picture, biggest first: it is shrunk
// to 32x32, and its pixels that are opaque and neither grey, near black
// nor near white are weighted by how vivid they are, binned by hue, and
// grown into clusters of neighbouring bins. Up to five clusters that cover
// at least 2% of the picture come back; none for a grey picture.
func Hues(picture image.Image) []Candidate {
	small := image.NewNRGBA(image.Rect(0, 0, shrunk, shrunk))
	draw.BiLinear.Scale(small, small.Bounds(), picture, picture.Bounds(), draw.Src, nil)
	return hues(small.Pix)
}

// hues reads the candidates of non-premultiplied RGBA pixels.
func hues(pixels []uint8) []Candidate {
	var weight, x, y [hueBins]float64
	opaque := 0
	for o := 0; o+3 < len(pixels); o += 4 {
		if pixels[o+3] < 128 {
			continue
		}
		opaque++
		lab := rgbToOklab(float64(pixels[o]), float64(pixels[o+1]), float64(pixels[o+2]))
		c := math.Hypot(lab[1], lab[2])
		if c < 0.04 || lab[0] < 0.2 || lab[0] > 0.95 {
			continue
		}
		w := min(1, c/0.16)
		bin := int(math.Floor(math.Mod(math.Atan2(lab[2], lab[1])*180/math.Pi+360, 360)/(360/hueBins))) % hueBins
		weight[bin] += w
		x[bin] += w * lab[1] / c
		y[bin] += w * lab[2] / c
	}
	if opaque == 0 {
		return nil
	}
	var order []int
	for bin, w := range weight {
		if w > 0 {
			order = append(order, bin)
		}
	}
	slices.SortStableFunc(order, func(p, q int) int { return cmp.Or(cmp.Compare(weight[q], weight[p]), cmp.Compare(p, q)) })
	type cluster struct{ w, x, y float64 }
	clusters := map[int]*cluster{}
	var seeds []int
	seedOf := [hueBins]int{}
	for i := range seedOf {
		seedOf[i] = -1
	}
	gap := func(p, q int) int {
		d := p - q
		if d < 0 {
			d = -d
		}
		return min(d, hueBins-d)
	}
	for _, bin := range order {
		seed := bin
		near := -1
		for _, n := range []int{seedOf[(bin+1)%hueBins], seedOf[(bin+hueBins-1)%hueBins]} {
			if n >= 0 && gap(n, bin) <= 3 && (near < 0 || clusters[n].w > clusters[near].w) {
				near = n
			}
		}
		if near >= 0 {
			seed = near
		}
		seedOf[bin] = seed
		c, ok := clusters[seed]
		if !ok {
			c = &cluster{}
			clusters[seed] = c
			seeds = append(seeds, seed)
		}
		c.w += weight[bin]
		c.x += x[bin]
		c.y += y[bin]
	}
	var out []Candidate
	for _, seed := range seeds {
		c := clusters[seed]
		candidate := Candidate{
			Hue:    math.Round(math.Mod(math.Atan2(c.y, c.x)*180/math.Pi+360, 360)*10) / 10,
			Weight: math.Round(c.w/float64(opaque)*1000) / 1000,
		}
		if candidate.Weight >= minWeight {
			out = append(out, candidate)
		}
	}
	slices.SortStableFunc(out, func(p, q Candidate) int { return cmp.Or(cmp.Compare(q.Weight, p.Weight), cmp.Compare(p.Hue, q.Hue)) })
	return out[:min(len(out), maxCandidates)]
}
