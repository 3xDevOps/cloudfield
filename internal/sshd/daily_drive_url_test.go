package sshd

import "testing"

// TestBrowserURLIsTheBrowsersForm: each address reads as a browser's URL
// parser serializes it; these are new URL(raw).href in Node 24.
func TestBrowserURLIsTheBrowsersForm(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"http://LOCALHOST:80/":                                  "http://localhost/",
		"http://bücher.example/a":                               "http://xn--bcher-kva.example/a",
		"http://127.1:3000/":                                    "http://127.0.0.1:3000/",
		"http://[0:0:0:0:0:0:0:1]:3000/x":                       "http://[::1]:3000/x",
		"http://localhost:3000/a/./b/../c":                      "http://localhost:3000/a/c",
		"HTTPS://Shop.Example.TEST:443/orders/42?tab=items#top": "https://shop.example.test/orders/42?tab=items#top",
		"http://[::ffff:127.0.0.1]/":                            "http://[::ffff:7f00:1]/",
		"http://0x7f.1/":                                        "http://127.0.0.1/",
		"http://localhost:3000":                                 "http://localhost:3000/",
		"http://localhost:3000/a|b^c?q=1&r=x":                   "http://localhost:3000/a|b%5Ec?q=1&r=x",
		"http://auth.localhost:3000/cb?code=1":                  "http://auth.localhost:3000/cb?code=1",
		"http://localhost:3000/%2e%2E/x":                        "http://localhost:3000/x",
		"http://localhost:03000/":                               "http://localhost:3000/",
		"http://localhost:3000/a b?c d#e f":                     "http://localhost:3000/a%20b?c%20d#e%20f",
		"http://localhost:3000/é?q=é#é":                         "http://localhost:3000/%C3%A9?q=%C3%A9#%C3%A9",
		"http://localhost:3000/a?q='x'#`y`":                     "http://localhost:3000/a?q=%27x%27#%60y%60",
		"http://[2001:db8:0:0:1:0:0:1]/":                        "http://[2001:db8::1:0:0:1]/",
		"http://[2001:0:0:1:0:0:0:1]/":                          "http://[2001:0:0:1::1]/",
		"http://0177.0.0.1/":                                    "http://127.0.0.1/",
		"http://4294967295/":                                    "http://255.255.255.255/",
		"http://EXAMPLE.com./x":                                 "http://example.com./x",
		"http://localhost:3000/a/..":                            "http://localhost:3000/",
		"http://localhost:3000/a/.":                             "http://localhost:3000/a/",
		"http://localhost:3000/?":                               "http://localhost:3000/?",
		"http://localhost:3000/#":                               "http://localhost:3000/#",
		"http://under_score.example/":                           "http://under_score.example/",
		"https://localhost:80/":                                 "https://localhost:80/",
	} {
		if got, err := browserURL(raw); err != nil || got != want {
			t.Errorf("browserURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"http://1.2.3.256/", "http://1.2.3.4.5/", "ftp://localhost/", "http://pat@localhost/", "http://localhost:99999/", " http://localhost/", "http://local\\host/"} {
		if got, err := browserURL(raw); err == nil {
			t.Errorf("browserURL(%q) = %q, want refused", raw, got)
		}
	}
}
