package main

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// memberColor implements `cloudfield member color <#rrggbb|auto>
// [member-id]`: choose your own color for both themes, or hand it back to
// the server, which draws one readable on both and a brighter one for the
// dark theme; a super admin may do either for another member.
func memberColor(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New(named("usage: cloudfield member color <#rrggbb|auto> [member-id]"))
	}
	params := protocol.MemberColorParams{Color: args[0]}
	if len(args) == 2 {
		params.MemberID = args[1]
	}
	if args[0] == "auto" {
		params.Color, params.Automatic = "", true
	} else if _, err := attribution.Normalize(args[0]); err != nil {
		return fmt.Errorf("invalid color %q: want #rrggbb or auto", args[0])
	}
	return withControl(func(c *protocol.Client) error {
		if params.Automatic {
			var info protocol.ServerInfoResult
			if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
				return err
			}
			if !slices.Contains(info.Features, protocol.FeatureAutomaticColor) {
				return fmt.Errorf("auto: server %s does not draw colors; choose one with %s, or update the server with %s",
					info.ServerVersion, named("cloudfield member color <#rrggbb>"), serverUpdateCommand(info))
			}
		}
		var res protocol.MemberColorResult
		if err := c.Call(protocol.MethodMemberColor, params, &res); err != nil {
			return err
		}
		name := res.Member.DisplayName
		if term.IsTerminal(int(os.Stdout.Fd())) {
			name = attribution.Sprint(res.Member.Color, name)
		}
		colors := colorCells(res.Member)
		if len(colors) == 1 {
			fmt.Printf("colored %s %s %s\n", res.Member.ID, name, colors[0])
			return nil
		}
		fmt.Printf("colored %s %s %s (dark theme %s), %s\n", res.Member.ID, name, colors[0], colors[1], colors[2])
		return nil
	})
}

// colorCells are a member's color on both themes, on the dark theme and
// whether it was chosen or drawn (auto); an older server reports only the
// first.
func colorCells(m protocol.Member) []string {
	if m.ColorDark == "" {
		return []string{m.Color}
	}
	pick := "auto"
	if m.ColorChosen {
		pick = "chosen"
	}
	return []string{m.Color, m.ColorDark, pick}
}
