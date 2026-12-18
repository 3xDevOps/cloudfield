package server

func init() {
	registerService("resource-map", func(d Deps) (Service, error) {
		if d.Config.ResourceMap && d.Runs != nil {
			d.SSH.Services.ResourceMap = d.Runs
		}
		return nil, nil
	})
}
