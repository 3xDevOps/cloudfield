package server

import "github.com/cloudfield-ai/cloudfield/internal/pictures"

func init() {
	registerService("pictures", func(d Deps) (Service, error) {
		st, ok := d.Store.(pictures.Store)
		if !ok || d.Config.PictureTransport == nil {
			return nil, nil
		}
		svc := pictures.New(st, d.Bus, d.Config.PictureTransport)
		d.SSH.Services.Pictures = svc
		return svc, nil
	})
}
