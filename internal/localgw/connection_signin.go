package localgw

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

var signInHandlers = map[string]func(*Gateway, *http.Request, []byte) (any, *protocol.Error){
	"connection.signin.listen":  (*Gateway).listenSignIn,
	"connection.signin.collect": (*Gateway).collectSignIn,
}

type pickup struct {
	timer   *time.Timer
	expires time.Time
	state   string
	result  protocol.ConnectionReturn
}

func (s *localState) expirePickup(handle string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPickup(handle)
}

func (s *localState) dropPickup(handle string) {
	if p := s.pickups[handle]; p != nil {
		p.timer.Stop()
		delete(s.pickups, handle)
	}
	if len(s.pickups) == 0 && s.listener != nil {
		_ = s.listener.Close()
		s.listener = nil
	}
}

func (s *localState) endPickups() {
	for h := range s.pickups {
		s.dropPickup(h)
	}
}

func localSignInError(code int, message string) *protocol.Error {
	data, _ := json.Marshal(map[string]string{"detail": message})
	return &protocol.Error{Code: code, Message: message, Data: data}
}

func linkChanged() *protocol.Error {
	return localSignInError(protocol.CodeInvalidState, "The server changed. Reopen Settings to sign in.")
}

func (g *Gateway) listenSignIn(_ *http.Request, data []byte) (any, *protocol.Error) {
	var p struct {
		GatewayLink string `json:"gateway_link"`
	}
	if protocol.DecodeConnectionParams(data, &p) != nil {
		return nil, invalidSignIn()
	}
	s := g.local
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.ctx.Err() != nil || p.GatewayLink != linkKey(s.cfg) {
		return nil, linkChanged()
	}
	handle, err := mintToken()
	if err != nil || len(s.pickups) >= 32 {
		return nil, localSignInError(protocol.CodeUnavailable, "Cannot start another sign-in.")
	}
	if s.listener == nil {
		ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(s.callbackPort))
		if err != nil && s.callbackPort != 0 {
			ln, err = net.Listen("tcp4", "127.0.0.1:0")
		}
		if err != nil {
			return nil, localSignInError(protocol.CodeUnavailable, "Cannot open the loopback sign-in listener.")
		}
		s.listener = ln
		s.callbackPort = ln.Addr().(*net.TCPAddr).Port
		server := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				result, ok := protocol.ConnectionCallback(r)
				status := http.StatusBadRequest
				s.mu.Lock()
				if ok && s.listener == ln && r.Host == ln.Addr().String() {
					for _, pickup := range s.pickups {
						if pickup.state == result.State && pickup.result.State == "" && time.Now().Before(pickup.expires) {
							pickup.result = result
							status = http.StatusOK
							break
						}
					}
				}
				s.mu.Unlock()
				protocol.WriteConnectionReturn(w, status)
			})}
		server.SetKeepAlivesEnabled(false)
		go func() {
			if err := server.Serve(ln); err != nil && !errors.Is(err, net.ErrClosed) {
				slog.Warn("loopback sign-in listener stopped", "error", err)
				s.mu.Lock()
				if s.listener == ln {
					s.endPickups()
				}
				s.mu.Unlock()
			}
		}()
	}
	if s.pickups == nil {
		s.pickups = make(map[string]*pickup)
	}
	s.pickups[handle] = &pickup{expires: time.Now().Add(10 * time.Minute), timer: time.AfterFunc(10*time.Minute, func() { s.expirePickup(handle) })}
	return map[string]any{"handle": handle, "port": s.callbackPort}, nil
}

func invalidSignIn() *protocol.Error {
	return localSignInError(protocol.CodeInvalidParams, "Invalid sign-in parameters.")
}

func (g *Gateway) collectSignIn(_ *http.Request, data []byte) (any, *protocol.Error) {
	var p struct {
		GatewayLink string `json:"gateway_link"`
		Handle      string `json:"handle"`
		State       string `json:"state"`
		Cancel      bool   `json:"cancel"`
	}
	if protocol.DecodeConnectionParams(data, &p) != nil {
		return nil, invalidSignIn()
	}
	s := g.local
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.ctx.Err() != nil || p.GatewayLink != linkKey(s.cfg) {
		return nil, linkChanged()
	}
	pickup := s.pickups[p.Handle]
	if pickup == nil || !time.Now().Before(pickup.expires) {
		s.dropPickup(p.Handle)
		return nil, localSignInError(protocol.CodeInvalidState, "Sign-in expired. Start again.")
	}
	if p.Cancel {
		s.dropPickup(p.Handle)
		return struct{}{}, nil
	}
	if p.State != "" {
		if len(p.State) != 43 || pickup.state != "" && pickup.state != p.State {
			return nil, invalidSignIn()
		}
		for _, other := range s.pickups {
			if other != pickup && other.state == p.State {
				return nil, invalidSignIn()
			}
		}
		pickup.state = p.State
	}
	if pickup.result.State == "" {
		return protocol.ConnectionSignInResult{Pending: true}, nil
	}
	s.dropPickup(p.Handle)
	return pickup.result, nil
}
