package edgeagent

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// measureTimeout bounds the measurement of one origin, both requests.
const measureTimeout = 5 * time.Second

// Regional is one measurement, taken at At, of how fast the edge and the
// regional relays it listed answer this server. Relay is the relay that
// answered fastest, empty when the edge did or no relay answered; the
// server reports it to the edge. Times holds each origin, the edge first.
type Regional struct {
	Relay string    `json:"relay,omitempty"`
	At    time.Time `json:"at"`
	Times []Timing  `json:"times"`
}

// Timing is how long Origin took to answer the second of two requests on
// one connection, or the error it failed with.
type Timing struct {
	Origin string        `json:"origin"`
	Took   time.Duration `json:"took,omitempty"`
	Error  string        `json:"error,omitempty"`
}

// chooseRegional measures the edge and the regional relays in listed now
// and every homeInterval while ctx lasts, and reports the fastest to the
// edge after each measurement. Only an edge at an http origin, which is a
// loopback one, may have this server measure an http relay, so an https
// edge never makes it send a request in plain HTTP. A relay the server
// could not attach a connection at is measured no more.
func (a *Agent) chooseRegional(ctx context.Context, s *session, listed []string) {
	var relays []string
	for _, o := range listed {
		if strings.HasPrefix(o, "https://") || strings.HasPrefix(a.origin, "http://") {
			relays = append(relays, o)
		}
	}
	if len(relays) == 0 {
		return
	}
	var last *Regional
	for {
		r := a.measure(ctx, s.edgeKey, s.included(relays))
		if ctx.Err() != nil {
			return
		}
		s.homeMu.Lock()
		r = s.setRegional(r)
		err := s.send(edgeproto.Home{RegionalRelay: r.Relay})
		s.homeMu.Unlock()
		if err != nil {
			return
		}
		if last == nil || last.Relay != r.Relay {
			slog.Info("edge: regional relay chosen", "edge", a.origin, "regional_relay", cmp.Or(r.Relay, "none, the edge answered fastest"), "times", r.Times)
		}
		last = &r
		select {
		case <-ctx.Done():
			return
		case <-time.After(a.homeInterval):
		}
	}
}

// measure times the edge and each of relays at once. A relay answers only
// with info RegionalInfo.Check accepts for key, the session's edge key.
// The fastest that answered is the result's Relay; the edge wins a tie,
// and when none answered.
func (a *Agent) measure(ctx context.Context, key ed25519.PublicKey, relays []string) Regional {
	times := make([]Timing, 1+len(relays))
	var wg sync.WaitGroup
	for i, origin := range append([]string{a.origin}, relays...) {
		url, check := origin+edgeproto.PathEdgeInfo, func([]byte) error { return nil }
		if i > 0 {
			url = origin + edgeproto.PathRegionalInfo
			check = func(body []byte) error {
				var info edgeproto.RegionalInfo
				if err := json.Unmarshal(body, &info); err != nil {
					return err
				}
				return info.Check(origin, key)
			}
		}
		wg.Go(func() {
			times[i] = Timing{Origin: origin}
			if took, err := secondAnswer(ctx, url, check); err != nil {
				times[i].Error = printableText(err.Error(), maxDialMessage)
			} else {
				times[i].Took = took
			}
		})
	}
	wg.Wait()
	best := 0
	for i, t := range times {
		if t.Error == "" && (times[best].Error != "" || t.Took < times[best].Took) {
			best = i
		}
	}
	r := Regional{At: time.Now(), Times: times}
	if best > 0 {
		r.Relay = times[best].Origin
	}
	return r
}

// secondAnswer sends two GET requests to url on one new connection and
// returns how long the second took to answer, with at most
// edgeproto.MaxRequestBodySize of its body, so that setting up the
// connection does not count. An answer whose body check refuses ends it
// with that error. It honours HTTPS_PROXY, as the control connection
// does.
func secondAnswer(ctx context.Context, url string, check func(body []byte) error) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, measureTimeout)
	defer cancel()
	// HTTP/1.1 only: an HTTP/2 connection whose stream a timeout is still
	// resetting is not idle, so CloseIdleConnections would leave it open,
	// and an HTTP/2 stream buffers up to 4 MiB of body however little is
	// read.
	var h1 http.Protocols
	h1.SetHTTP1(true)
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment, MaxResponseHeaderBytes: 64 << 10, Protocols: &h1}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: noRedirect.CheckRedirect}
	var took time.Duration
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		// The status comes first: the body of a 101 is the bare connection,
		// whose reads no deadline ends.
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return 0, fmt.Errorf("GET %s answered %d %s", url, resp.StatusCode, http.StatusText(resp.StatusCode))
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, edgeproto.MaxRequestBodySize))
		_ = resp.Body.Close()
		took = time.Since(start)
		if err == nil {
			err = check(body)
		}
		if err != nil {
			return 0, fmt.Errorf("GET %s: %w", url, err)
		}
	}
	return took, nil
}

// included is relays without those excludeRegional left out.
func (s *session) included(relays []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(relays), func(o string) bool {
		return slices.ContainsFunc(s.excluded, func(t Timing) bool { return t.Origin == o })
	})
}

// excludeRegional leaves relay, where attaching a connection failed with
// cause, out of s's later measurements, shows the failure in the status,
// and tells the edge at once that this server has no relay.
func (s *session) excludeRegional(relay string, cause error) error {
	s.homeMu.Lock()
	defer s.homeMu.Unlock()
	s.mu.Lock()
	if !slices.ContainsFunc(s.excluded, func(t Timing) bool { return t.Origin == relay }) {
		s.excluded = append(s.excluded, Timing{Origin: relay, Error: printableText("no connection could be attached there: "+cause.Error(), maxDialMessage)})
	}
	last := s.regional
	s.mu.Unlock()
	if last != nil {
		s.setRegional(*last)
	}
	return s.send(edgeproto.Home{})
}

// setRegional keeps r as s's latest measurement, has recordBeats write it
// to the status file, and returns it as kept: a relay excludeRegional left
// out is not its choice, and that relay's timing is its failure.
func (s *session) setRegional(r Regional) Regional {
	s.mu.Lock()
	r.Times = slices.Clone(r.Times)
	for _, failed := range s.excluded {
		r.Times = append(slices.DeleteFunc(r.Times, func(t Timing) bool { return t.Origin == failed.Origin }), failed)
		if r.Relay == failed.Origin {
			r.Relay = ""
		}
	}
	s.regional = &r
	s.mu.Unlock()
	select {
	case s.measured <- struct{}{}:
	default:
	}
	return r
}
