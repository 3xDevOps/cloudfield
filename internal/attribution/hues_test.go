package attribution

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"testing"
)

const side = 32

// picture is a side x side opaque picture: top above split of its height,
// bottom below, as the pixels the TypeScript tests read.
func picture(top, bottom [3]uint8, split float64) []uint8 {
	pixels := make([]uint8, 0, side*side*4)
	for y := range side {
		for range side {
			c := bottom
			if float64(y) < side*split {
				c = top
			}
			pixels = append(pixels, c[0], c[1], c[2], 255)
		}
	}
	return pixels
}

// random is the TypeScript tests' mulberry32 generator.
func random(seed uint32) func() float64 {
	return func() float64 {
		seed += 0x6d2b79f5
		t := (seed ^ seed>>15) * (1 | seed)
		t ^= t + (t^t>>7)*(61|t)
		return float64(t^t>>14) / 4294967296
	}
}

func randomPictures(seed uint32, count int) [][]uint8 {
	next := random(seed)
	rgb := func() [3]uint8 {
		return [3]uint8{uint8(next() * 256), uint8(next() * 256), uint8(next() * 256)}
	}
	out := make([][]uint8, count)
	for i := range out {
		top, bottom := rgb(), rgb()
		out[i] = picture(top, bottom, 0.3+next()*0.4)
	}
	return out
}

func TestHuesFindTheDominantHueFirstAndSkipGrey(t *testing.T) {
	sunset := hues(picture([3]uint8{240, 120, 40}, [3]uint8{40, 40, 120}, 0.7))
	if len(sunset) != 2 || sunset[0].Weight <= sunset[1].Weight || hueGap(sunset[0].Hue, 50) >= 20 {
		t.Errorf("sunset = %+v, want the orange first, then the blue", sunset)
	}
	for name, pixels := range map[string][]uint8{
		"grey":        picture([3]uint8{128, 128, 128}, [3]uint8{20, 20, 20}, 0.65),
		"black white": picture([3]uint8{255, 255, 255}, [3]uint8{0, 0, 0}, 0.65),
		"see-through": make([]uint8, side*side*4),
	} {
		if got := hues(pixels); len(got) != 0 {
			t.Errorf("%s = %+v, want none", name, got)
		}
	}
}

// The candidates match those the TypeScript version read from the same
// pictures, kept in testdata/assign.json, within their rounding.
func TestHuesMatchTheTypeScriptVersion(t *testing.T) {
	teams := loadTeams(t)
	pictures := map[string][][]uint8{
		"skies": {
			picture([3]uint8{110, 170, 230}, [3]uint8{236, 236, 240}, 0.65),
			picture([3]uint8{90, 150, 220}, [3]uint8{70, 72, 80}, 0.65),
			picture([3]uint8{135, 195, 240}, [3]uint8{250, 250, 250}, 0.8),
		},
		"red green blue": {
			picture([3]uint8{220, 40, 50}, [3]uint8{220, 40, 50}, 0.65),
			picture([3]uint8{40, 170, 70}, [3]uint8{40, 170, 70}, 0.65),
			picture([3]uint8{40, 90, 230}, [3]uint8{40, 90, 230}, 0.65),
		},
		"random 99": randomPictures(99, 16),
	}
	for seed := uint32(1); seed <= 40; seed++ {
		pictures["random "+strconv.Itoa(int(seed))] = randomPictures(seed, 13)
	}
	for name, team := range pictures {
		for i, pixels := range team {
			got, want := hues(pixels), teams[name].Members[i].Candidates
			if len(got) != len(want) {
				t.Errorf("%s member %d = %+v, want %+v", name, i, got, want)
				continue
			}
			for j := range got {
				if math.Abs(got[j].Hue-want[j].Hue) > 0.1 || math.Abs(got[j].Weight-want[j].Weight) > 0.001 {
					t.Errorf("%s member %d = %+v, want %+v", name, i, got, want)
					break
				}
			}
		}
	}
}

// Hues shrinks a picture of any size first.
func TestHuesShrinkAPictureFirst(t *testing.T) {
	big := image.NewNRGBA(image.Rect(0, 0, 96, 96))
	for y := range 96 {
		for x := range 96 {
			c := color.NRGBA{40, 90, 230, 255}
			if y >= 48 {
				c = color.NRGBA{240, 240, 240, 255}
			}
			big.SetNRGBA(x, y, c)
		}
	}
	got := Hues(big)
	if len(got) != 1 || hueGap(got[0].Hue, hues(picture([3]uint8{40, 90, 230}, [3]uint8{40, 90, 230}, 1))[0].Hue) > 1 ||
		math.Abs(got[0].Weight-0.5) > 0.05 {
		t.Errorf("Hues = %+v, want one blue covering half", got)
	}
}
