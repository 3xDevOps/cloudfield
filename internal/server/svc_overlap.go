package server

func init() {
	registerService("overlap", func(d Deps) (Service, error) {
		d.SSH.Services.Overlaps = d.Radar
		return d.Radar, nil
	})
}
