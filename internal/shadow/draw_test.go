package shadow

import "testing"

func TestHiddenShareIsAboutOneInFive(t *testing.T) {
	t.Parallel()
	const n = 10_000
	hidden := 0
	for range n {
		h, err := hiddenDraw(nil)
		if err != nil {
			t.Fatal(err)
		}
		if h {
			hidden++
		}
	}
	// One in five of 10,000 is 2,000 with a standard deviation of 40;
	// the bounds are over six deviations wide.
	if hidden < 1750 || hidden > 2250 {
		t.Fatalf("%d of %d draws were hidden; want about one in five", hidden, n)
	}
}

func TestOnlyQuestionAndPermissionItemsAreDrawn(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]bool{
		QuestionItem("q-1"):              true,
		PermissionItem("run-a", "req-1"): true,
		CallItem("card-1"):               false,
		"input:run-a:req-1":              false,
	} {
		if drawable(key) != want {
			t.Errorf("drawable(%q) = %v; want %v", key, !want, want)
		}
	}
}
