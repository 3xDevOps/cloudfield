package protocol

import (
	"strings"
	"testing"
)

func TestValidateQuestionPicturesAndGroup(t *testing.T) {
	picture := func() QuestionPicture {
		return QuestionPicture{PacketID: "pk1", ArtifactID: "ar1", Viewport: PictureViewportPhone, Caption: "Weekly", Alt: "Bars by week"}
	}
	choice := func(change func(*CoordQuestionChoice)) CoordQuestionChoice {
		c := CoordQuestionChoice{Default: "a", Group: &QuestionGroup{ID: "charts", Name: "Weekly insights"},
			Options: []CoordQuestionOption{{ID: "a", Label: "Daily"}, {ID: "b", Label: "Weekly", Pictures: []QuestionPicture{picture()}}}}
		if change != nil {
			change(&c)
		}
		return c
	}
	if err := ValidateQuestion("Which chart?", choice(nil)); err != nil {
		t.Fatalf("valid question: %v", err)
	}
	for name, change := range map[string]func(*CoordQuestionChoice){
		"five pictures": func(c *CoordQuestionChoice) {
			c.Options[1].Pictures = []QuestionPicture{picture(), picture(), picture(), picture(), picture()}
		},
		"no packet":     func(c *CoordQuestionChoice) { c.Options[1].Pictures[0].PacketID = "" },
		"artifact path": func(c *CoordQuestionChoice) { c.Options[1].Pictures[0].ArtifactID = "../ar1" },
		"long artifact": func(c *CoordQuestionChoice) {
			c.Options[1].Pictures[0].ArtifactID = strings.Repeat("a", CoordMaxPictureIDBytes+1)
		},
		"tablet viewport": func(c *CoordQuestionChoice) { c.Options[1].Pictures[0].Viewport = "tablet" },
		"no caption":      func(c *CoordQuestionChoice) { c.Options[1].Pictures[0].Caption = " " },
		"long caption": func(c *CoordQuestionChoice) {
			c.Options[1].Pictures[0].Caption = strings.Repeat("c", CoordMaxPictureCaptionBytes+1)
		},
		"no alt": func(c *CoordQuestionChoice) { c.Options[1].Pictures[0].Alt = "" },
		"long alt": func(c *CoordQuestionChoice) {
			c.Options[1].Pictures[0].Alt = strings.Repeat("a", CoordMaxPictureAltBytes+1)
		},
		"empty group id":   func(c *CoordQuestionChoice) { c.Group.ID = "" },
		"group id spaces":  func(c *CoordQuestionChoice) { c.Group.ID = "two words" },
		"long group name":  func(c *CoordQuestionChoice) { c.Group.Name = strings.Repeat("n", CoordMaxGroupNameBytes+1) },
		"invalid alt utf8": func(c *CoordQuestionChoice) { c.Options[1].Pictures[0].Alt = "\xff" },
	} {
		if err := ValidateQuestion("Which chart?", choice(change)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if choice(func(c *CoordQuestionChoice) { c.Options = nil; c.Default = "" }).Empty() {
		t.Error("a choice with only a group is empty")
	}
}
