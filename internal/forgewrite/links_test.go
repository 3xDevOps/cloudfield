package forgewrite

import "testing"

func TestPullRequestLinkHasTheRepositorysForm(t *testing.T) {
	const want = "https://github.com/acme/app/pull/12"
	head := "1111111111111111111111111111111111111111"
	for name, link := range map[string]string{
		"right":      want,
		"host":       "https://github.example/acme/app/pull/12",
		"scheme":     "http://github.com/acme/app/pull/12",
		"repository": "https://github.com/acme/other/pull/12",
		"number":     "https://github.com/acme/app/pull/13",
		"userinfo":   "https://someone@github.com/acme/app/pull/12",
		"suffix":     "https://github.com/acme/app/pull/12/files",
	} {
		api := newFakeAPI(t)
		api.link = link
		s := api.service(fakeLogins{token: madeUpToken})
		created, err := s.CreatePR(t.Context(), target(), "Fix it", "Body", false)
		if err != nil || created.URL != want {
			t.Fatalf("%s: created link = %q, %v", name, created.URL, err)
		}
		open := pullJSON("acme:cloudfield/fix-it", "open", head)
		open["html_url"] = link
		api.open, api.pull = []map[string]any{open}, open
		found, err := s.FindOpenPR(t.Context(), target())
		if err != nil || found == nil || found.URL != want {
			t.Fatalf("%s: found link = %+v, %v", name, found, err)
		}
		merged, err := s.MergePR(t.Context(), target(), 12, "squash", head)
		if err != nil || merged.URL != want {
			t.Fatalf("%s: merged link = %q, %v", name, merged.URL, err)
		}
	}
}
