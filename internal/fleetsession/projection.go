package fleetsession

import (
	"fmt"
	"math"

	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

// ProjectFloors counts every held floor for admission, including pending
// starts. InFlight includes unsettled attempts. A finished session keeps
// its floor until confirmed ended, but only awake sessions add CPU weight.
func ProjectFloors(team teamslice.Team, use wakepool.TeamUse) (admission, weight teamslice.Team, err error) {
	if team.Awake < 0 || use.Awake < 0 || use.InFlight < 0 || use.Awake > math.MaxInt64/1000-use.InFlight {
		return admission, weight, fmt.Errorf("fleet sessions: session floors out of range")
	}
	if team.Awake > use.Awake {
		return admission, weight, fmt.Errorf("%d sessions are awake and only %d hold a floor", team.Awake, use.Awake)
	}
	admission, weight = team, team
	admission.Awake = use.Awake + use.InFlight
	weight.Paused, weight.Stopped = 0, 0
	return admission, weight, nil
}
