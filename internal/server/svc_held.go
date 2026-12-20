package server

func init() {
	registerService("held", func(d Deps) (Service, error) {
		if d.Runs != nil {
			d.SSH.Services.Held = d.Runs
		}
		return nil, nil
	})
}
