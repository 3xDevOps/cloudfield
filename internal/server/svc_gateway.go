package server

// The gateway read seam: run.patch is a control-channel method with no
// background service of its own, so this builder only attaches the git
// engine's patch renderer and returns no Service.
func init() {
	registerService("gateway", func(d Deps) (Service, error) {
		if d.Git != nil {
			d.SSH.Services.Patch = d.Git
			d.SSH.Services.Files = d.Git
		}
		return nil, nil
	})
}
