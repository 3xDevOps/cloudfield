package attribution

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// team is one case of testdata/assign.json: members in join order, and
// the colors Assign draws for them in each theme. The dark ones are those
// the TypeScript version drew; it reads a light color on the light panel
// only, so the light ones are this version's. The candidates came from
// small synthetic pictures: two-tone random ones, blue skies, red, green
// and blue.
type team struct {
	Name    string
	Members []MemberInput
	Dark    []string
	Light   []string
}

func loadTeams(t *testing.T) map[string]team {
	t.Helper()
	raw, err := os.ReadFile("testdata/assign.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []team
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	teams := make(map[string]team, len(list))
	for _, tm := range list {
		teams[tm.Name] = tm
	}
	return teams
}

func (tm team) want(theme Theme) []string {
	if theme == Dark {
		return tm.Dark
	}
	return tm.Light
}

func minPairDistance(colors []string) float64 {
	low := math.Inf(1)
	for i := range colors {
		for j := i + 1; j < len(colors); j++ {
			low = min(low, Distance(colors[i], colors[j]))
		}
	}
	return low
}

func hue(hex string) float64 {
	l := hexToOklab(hex)
	return math.Mod(math.Atan2(l[2], l[1])*180/math.Pi+360, 360)
}

func hueGap(a, b float64) float64 { return min(math.Abs(a-b), 360-math.Abs(a-b)) }

// Go and JavaScript may round the last bit of a float differently, so a
// dark channel may differ by one.
func TestAssignMatchesTheTestVectors(t *testing.T) {
	for _, tm := range loadTeams(t) {
		for _, theme := range Themes {
			got := Assign(tm.Members, theme)
			for i, want := range tm.want(theme) {
				g, w := hexToRgb(got[i]), hexToRgb(want)
				for c := range g {
					if math.Abs(g[c]-w[c]) > 1 {
						t.Errorf("%s %s member %d = %s, want %s", tm.Name, theme, i, got[i], want)
						break
					}
				}
			}
		}
	}
}

func TestThreeBlueSkiesGetThreeCoolColorsThatTellApart(t *testing.T) {
	sky := loadTeams(t)["skies"]
	for _, theme := range Themes {
		colors := Assign(sky.Members, theme)
		if len(slices.Compact(slices.Sorted(slices.Values(colors)))) != 3 {
			t.Errorf("%s: %v are not three colors", theme, colors)
		}
		if d := minPairDistance(colors); d < MinDistance {
			t.Errorf("%s: %v are %.3f apart", theme, colors, d)
		}
		for _, c := range colors {
			if h := hue(c); h < 180 || h > 300 {
				t.Errorf("%s: %s at hue %.0f is not a cool color", theme, c, h)
			}
		}
	}
}

func TestRedGreenAndBlueKeepTheirOwnHues(t *testing.T) {
	rgb := loadTeams(t)["red green blue"]
	for _, theme := range Themes {
		for i, c := range Assign(rgb.Members, theme) {
			if gap := hueGap(hue(c), rgb.Members[i].Candidates[0].Hue); gap > 6 {
				t.Errorf("%s: %s drifted %.0f degrees from its picture", theme, c, gap)
			}
		}
	}
}

func TestTwelveMembersWithRandomPicturesAllClearTheMinimumDistance(t *testing.T) {
	teams := loadTeams(t)
	for seed := 1; seed <= 40; seed++ {
		name := "random " + strconv.Itoa(seed)
		for _, theme := range Themes {
			if d := minPairDistance(Assign(teams[name].Members[:12], theme)); d < MinDistance {
				t.Errorf("%s %s: %.3f", name, theme, d)
			}
		}
	}
}

// The ids are shaped like the store's: mem- and ten Crockford characters.
func TestThirteenMembersWithoutPicturesAllClearTheMinimumDistance(t *testing.T) {
	const crockford = "0123456789abcdefghjkmnpqrstvwxyz"
	r := rand.New(rand.NewPCG(1, 0))
	for team := range 20 {
		members := make([]MemberInput, 13)
		for i := range members {
			id := []byte("mem-")
			for range 10 {
				id = append(id, crockford[r.IntN(len(crockford))])
			}
			members[i].ID = string(id)
		}
		for _, theme := range Themes {
			if d := minPairDistance(Assign(members, theme)); d < MinDistance {
				t.Errorf("team %d %s: %.3f", team, theme, d)
			}
		}
	}
}

func TestMembersWithoutPicturesGetAColorFromTheirID(t *testing.T) {
	teams := loadTeams(t)
	gus := teams["gus"].Members
	once := Assign(gus, Dark)
	if again := Assign(gus, Dark); !slices.Equal(again, once) {
		t.Errorf("gus drew %v, then %v", once, again)
	}
	if other := Assign(teams["another"].Members, Dark); slices.Equal(other, once) {
		t.Errorf("another member drew gus's %v", once)
	}
	if d := minPairDistance(Assign(teams["six without pictures"].Members, Dark)); d < MinDistance {
		t.Errorf("six members without pictures are %.3f apart", d)
	}
}

func TestAddingAMemberAtTheEndNeverChangesEarlierColors(t *testing.T) {
	teams := loadTeams(t)
	for seed := 1; seed <= 20; seed++ {
		members := teams["random "+strconv.Itoa(seed)].Members
		for _, theme := range Themes {
			if all, first := Assign(members, theme), Assign(members[:12], theme); !slices.Equal(all[:12], first) {
				t.Errorf("seed %d %s: %v became %v", seed, theme, first, all[:12])
			}
		}
	}
}

func TestAHandPickedColorIsKeptAndOthersAvoidIt(t *testing.T) {
	sky := loadTeams(t)["skies"].Members
	automatic := Assign(sky, Dark)
	fixed := slices.Clone(sky)
	fixed[1].Fixed = strings.ToUpper(automatic[0])
	colors := Assign(fixed, Dark)
	if colors[1] != automatic[0] {
		t.Errorf("the fixed color became %s, want %s", colors[1], automatic[0])
	}
	if colors[0] == automatic[0] {
		t.Errorf("the first member kept %s, which the second fixed", colors[0])
	}
	if d := minPairDistance(colors); d < MinDistance {
		t.Errorf("%v are %.3f apart", colors, d)
	}
}

// readOn is the panels a theme's colors read on: a Light color is the one
// a client that knows only one color shows on both themes.
func readOn(theme Theme) []Theme {
	if theme == Light {
		return Themes
	}
	return []Theme{Dark}
}

func TestEveryColorIsReadableOnItsPanel(t *testing.T) {
	hex := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	teams := loadTeams(t)
	many := make([]MemberInput, 60)
	for i := range many {
		many[i].ID = "member-" + strconv.Itoa(i)
	}
	for _, members := range [][]MemberInput{teams["skies"].Members, teams["random 7"].Members[:12], teams["random 99"].Members, teams["eight without pictures"].Members, many} {
		for _, theme := range Themes {
			for _, c := range Assign(members, theme) {
				if !hex.MatchString(c) {
					t.Errorf("%s: %q is not #rrggbb", theme, c)
					continue
				}
				for _, panel := range readOn(theme) {
					if ratio := contrast(c, panels[panel]); ratio < minContrast {
						t.Errorf("%s: %s has contrast %.2f on the %s panel", theme, c, ratio, panel)
					}
				}
			}
		}
	}
}

// Assign draws every color as a tier's shade of a whole-degree hue, so
// these are every color it can draw.
func TestEveryShadeOfEveryHueIsReadable(t *testing.T) {
	for hue := range 360 {
		for _, theme := range Themes {
			for _, shade := range tiers[theme] {
				c := paint(theme, shade, float64(hue))
				for _, panel := range readOn(theme) {
					if ratio := contrast(c, panels[panel]); ratio < minContrast {
						t.Errorf("%s hue %d %+v: %s has contrast %.2f on the %s panel", theme, hue, shade, c, ratio, panel)
					}
				}
			}
		}
	}
}
