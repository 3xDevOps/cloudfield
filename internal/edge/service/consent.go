package edge

import "net/http"

// Both documents share this version. Change it when either changes.
const consentVersion = "2026-12-26.4"
const consentTitle = "Review Cloudfield’s terms"

type consentData struct {
	Version, Next string
}

// signedIn asks for separate review if the sign-in lacked the current
// notice or the terms have changed. Device tokens and the separate,
// sessionless reviewer flow don't use this handler.
func (s *Service) signedIn(h func(http.ResponseWriter, *http.Request, visitor) error) http.HandlerFunc {
	return s.withSession(func(w http.ResponseWriter, r *http.Request, v visitor) error {
		if !s.pair(r).hosted || v.AcceptedVersion == consentVersion {
			return h(w, r, v)
		}
		status, next := http.StatusOK, localPath(r.URL.RequestURI())
		if r.Method == http.MethodPost {
			// A form left open across a version change must not be replayed.
			status = http.StatusForbidden
			switch r.URL.Path {
			case "/device", "/device/confirm":
				next = "/device"
			case "/devices/revoke":
				next = "/devices"
			default:
				next = "/servers"
			}
		}
		s.render(w, status, "consent", s.view(&v, consentTitle, consentData{Version: consentVersion, Next: next}))
		return nil
	})
}

func (s *Service) acceptTerms(w http.ResponseWriter, r *http.Request, v visitor) error {
	if !s.pair(r).hosted {
		http.NotFound(w, r)
		return nil
	}
	// Only the submit button carries the version the person agreed to.
	if r.PostForm.Get("agree") != consentVersion {
		return pageErr(http.StatusBadRequest, "review the current terms before agreeing")
	}
	if v.AcceptedVersion != consentVersion {
		if err := s.store.AcceptTerms(r.Context(), v.ID, consentVersion, s.now()); err != nil {
			return err
		}
	}
	http.Redirect(w, r, localPath(r.PostForm.Get("next")), http.StatusSeeOther)
	return nil
}
