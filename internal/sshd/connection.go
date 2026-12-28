package sshd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type ConnectionService struct {
	DB     *store.DB
	Images interface {
		Images(context.Context, *domain.Member) ([]string, error)
		CheckImage(context.Context, *domain.Member, string) error
	}
	List func(context.Context, domain.ConnectionMember, func(context.Context) error) ([]connection.Tool, error)

	ReviewRequested chan<- struct{}
}

type settingsCall struct {
	*ConnectionService
	server                 *Server
	ctx                    context.Context
	actor                  domain.MemberID
	method, tab            string
	admin, device, removal bool
}

func init() {
	registerConnection(protocol.MethodConnectionCatalog, permissions.View, (*settingsCall).catalog)
	registerConnection(protocol.MethodConnectionPreview, permissions.ServerAdmin, (*settingsCall).preview)
	registerConnection(protocol.MethodConnectionAdd, permissions.ServerAdmin, (*settingsCall).configure)
	registerConnection(protocol.MethodConnectionUpdate, permissions.ServerAdmin, (*settingsCall).configure)
	registerConnection(protocol.MethodConnectionRefresh, permissions.View, (*settingsCall).refresh)
	registerConnection(protocol.MethodConnectionReview, permissions.ServerAdmin, (*settingsCall).review)
	registerConnection(protocol.MethodConnectionReviewRequest, permissions.View, (*settingsCall).review)
	registerConnection(protocol.MethodConnectionReviewWithdraw, permissions.View, (*settingsCall).review)
}

func registerConnection[P any](name string, capability permissions.Capability, handle func(*settingsCall, P) (any, error)) {
	registerGuarded(name, capability, nil, func(s *Server, ctx context.Context, actor domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		svc := s.cfg.Services.Connections
		if svc == nil {
			return nil, settingsError(protocol.CodeUnavailable, "Connections are off.", "open")
		}
		var binding protocol.ConnectionCatalogParams
		if len(raw) > 0 && json.Unmarshal(raw, &binding) != nil {
			return nil, settingsError(protocol.CodeInvalidParams, "Check the connection settings.", "open")
		}
		catalog := name == protocol.MethodConnectionCatalog
		removal := catalog && binding.RemovalOnly && binding.ID == ""
		if !removal && (s.cfg.ConnectionAccess == nil || !s.cfg.ConnectionAccess(ctx, actor)) {
			return nil, settingsError(protocol.CodeDenied, "Turn on your Assistant to use Connections.", "open")
		}
		person, perr := s.connectionPerson(ctx, actor, binding.Tab, catalog)
		if perr != nil {
			return nil, perr
		}
		a := &settingsCall{ConnectionService: svc, server: s, ctx: ctx, actor: actor, method: name, tab: cmp.Or(person.Tab, binding.Tab), removal: removal, device: person.Device != ""}
		member, err := s.memberFor(ctx, actor)
		if err != nil {
			return nil, settingsFailure(err)
		}
		a.admin = !a.removal && permissions.Check(permissions.ServerAdmin, permissions.ActorOf(member), permissions.Target{}) == nil
		if capability == permissions.ServerAdmin && !a.admin {
			return nil, settingsError(protocol.CodeDenied, "Super admin access is required.", "open")
		}
		var p P
		if name == protocol.MethodConnectionPreview {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			err = decoder.Decode(&p)
		} else {
			p, err = protocol.DecodeParams[P](raw)
		}
		if err != nil {
			return nil, settingsError(protocol.CodeInvalidParams, "Check the connection settings.", "open")
		}
		out, err := handle(a, p)
		if err != nil {
			return nil, settingsFailure(err)
		}
		return out, nil
	})
}

func (a *settingsCall) access(ctx context.Context, id domain.MemberID) bool {
	allowed := a.server.cfg.ConnectionAccess
	return allowed != nil && allowed(ctx, id)
}

func (a *settingsCall) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	person, perr := a.server.connectionPerson(ctx, a.actor, a.tab, false)
	if perr != nil {
		return perr
	}
	m, err := a.server.memberFor(ctx, a.actor)
	if err != nil {
		return err
	}
	if m.Pending || (a.device && person.Device == "") || (a.admin && m.Role != domain.RoleSuperAdmin) || (!a.removal && !a.access(ctx, a.actor)) {
		return settingsError(protocol.CodeDenied, "Check your access to Connections.", "open")
	}
	return nil
}

func settingsError(code int, message, action string) *protocol.Error {
	data, _ := json.Marshal(map[string]string{"action": action, "detail": message})
	return &protocol.Error{Code: code, Message: message, Data: data}
}

func settingsChanged() *protocol.Error {
	return settingsError(protocol.CodeInvalidState, "This connection changed while you were editing it.", "review_changes")
}

func settingsFailure(err error) *protocol.Error {
	var perr *protocol.Error
	var conflict *domain.ConnectionError
	var stdio *connection.StdioError
	var remote *connection.Error
	var auth *connection.AuthError
	switch {
	case errors.As(err, &perr):
		return perr
	case errors.As(err, &conflict):
		switch conflict.Reason {
		case "connection_changed", "target_changed", "request_changed":
			return settingsChanged()
		case "signin_required":
			return settingsError(protocol.CodeInvalidState, "Sign in again.", "sign_in")
		default:
			return settingsError(protocol.CodeInvalidState, conflict.Error(), conflict.Action)
		}
	case errors.As(err, &auth):
		action := "open"
		if auth.NeedsSignIn {
			action = "sign_in"
		}
		return settingsError(protocol.CodeInvalidState, auth.Error(), action)
	case errors.As(err, &stdio):
		return settingsError(protocol.CodeInvalidState, stdio.Error(), stdio.Action)
	case errors.As(err, &remote):
		const detail = "Could not read the connection. Try again."
		data, _ := json.Marshal(map[string]string{"action": "refresh", "detail": detail, "diagnostic": remote.Error()})
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: detail, Data: data}
	case errors.Is(err, store.ErrNotFound):
		return settingsChanged()
	default:
		return settingsError(protocol.CodeUnavailable, "Could not read the connection. Try again.", "open")
	}
}

func (a *settingsCall) resolve(id string, generation int64) (domain.Connection, error) {
	c, err := a.DB.GetConnection(a.ctx, a.actor, id)
	if err != nil {
		return c, err
	}
	if note, ok := a.ctx.Value(auditNoteKey{}).(*auditNote); ok {
		note.connectionID = c.ID
	}
	if c.Generation != generation {
		return c, settingsChanged()
	}
	return c, nil
}

func (a *settingsCall) callback() string {
	if a.device {
		return "http://127.0.0.1/connection/callback"
	}
	return a.server.connectionDashboardOrigin() + "/connection/callback"
}

func connectionDestination(endpoint, callback string, c connection.OAuthConfig) protocol.ConnectionDestination {
	out := protocol.ConnectionDestination{Endpoint: endpoint, Callback: callback, Issuer: c.Issuer, AuthorizationEndpoint: c.AuthorizationEndpoint, TokenEndpoint: c.TokenEndpoint, RegistrationEndpoint: c.RegistrationEndpoint, Scopes: c.Scopes}
	out.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint+"\x00"+callback+"\x00"+connection.OAuthDigest(c))))
	return out
}

func (a *settingsCall) discover(p protocol.ConnectionPreviewParams) (connection.OAuthConfig, error) {
	options := connection.OAuthConfig{ClientMode: p.OAuthMode, AuthMethod: "none", Scopes: p.Scopes}
	switch p.OAuthMode {
	case "registered":
		if strings.TrimSpace(p.ClientID) == "" || len(p.ClientID) > 1024 {
			return connection.OAuthConfig{}, settingsError(protocol.CodeInvalidParams, "Enter the client ID.", "open")
		}
		if p.AuthMethod != "none" && p.AuthMethod != "client_secret_basic" && p.AuthMethod != "client_secret_post" {
			return connection.OAuthConfig{}, settingsError(protocol.CodeInvalidParams, "Choose how to send the client secret.", "open")
		}
		options.ClientID, options.AuthMethod, options.AnyPort = p.ClientID, p.AuthMethod, a.device
	case "dynamic":
		if p.ClientID != "" || p.AuthMethod != "" {
			return connection.OAuthConfig{}, settingsError(protocol.CodeInvalidParams, "Choose Registered client.", "open")
		}
	default:
		return connection.OAuthConfig{}, settingsError(protocol.CodeInvalidParams, "Choose a sign-in method.", "open")
	}
	return a.server.cfg.ConnectionSignIn.Discover(a.ctx, p.Endpoint, options)
}

func (a *settingsCall) preview(p protocol.ConnectionPreviewParams) (any, error) {
	cfg, err := a.discover(p)
	if err != nil {
		return nil, err
	}
	if err := a.check(a.ctx); err != nil {
		return nil, err
	}
	return connectionDestination(p.Endpoint, a.callback(), cfg), nil
}

func (a *settingsCall) configure(p protocol.ConnectionConfigParams) (any, error) {
	cfg := domain.ConnectionConfig{Label: strings.TrimSpace(p.Label), Endpoint: p.Endpoint, RunnerRef: p.ImageID, Transport: p.Transport, AuthKind: p.AuthKind, OAuthMode: p.OAuthMode}
	var options connection.OAuthConfig
	retainDestination := p.Transport == "" && p.AuthKind == "" && p.OAuthMode == "" && p.Endpoint == "" && p.ImageID == "" && p.Digest == ""
	update := a.method == protocol.MethodConnectionUpdate
	if update {
		old, err := a.resolve(p.ID, p.Generation)
		if err != nil {
			return nil, err
		}
		cfg.Label = cmp.Or(cfg.Label, old.Label)
		cfg.Transport = cmp.Or(cfg.Transport, old.Transport)
		cfg.AuthKind = cmp.Or(cfg.AuthKind, old.AuthKind)
		if cfg.Transport == old.Transport {
			cfg.Endpoint = cmp.Or(cfg.Endpoint, old.Endpoint)
			cfg.RunnerRef = cmp.Or(cfg.RunnerRef, old.RunnerRef)
		}
		if cfg.AuthKind == "oauth" {
			cfg.OAuthMode = cmp.Or(cfg.OAuthMode, old.OAuthMode)
		}
		cfg.Disabled = old.Disabled
		if p.Disabled != nil {
			cfg.Disabled = *p.Disabled
		}
		if retainDestination {
			if p.Disabled == nil && p.Label == "" {
				return nil, settingsChanged()
			}
			cfg.OAuthDigest = old.OAuthDigest
			if cfg.AuthKind == "oauth" {
				options, err = a.server.cfg.ConnectionSignIn.OAuth(a.ctx, old)
				if err != nil && !cfg.Disabled {
					return nil, err
				}
				if !cfg.Disabled && options.AuthMethod != "" && options.AuthMethod != "none" {
					return nil, settingsError(protocol.CodeInvalidParams, "Enter the client secret to enable this connection.", "review_changes")
				}
			}
		}
	} else if p.Disabled != nil || p.ID != "" || p.Generation != 0 {
		return nil, settingsChanged()
	}
	if (cfg.AuthKind != "oauth" || retainDestination) && (len(p.Scopes) != 0 || p.AuthMethod != "" || p.ClientID != "" || p.ClientSecret != "") {
		return nil, settingsChanged()
	}
	switch cfg.Transport {
	case "stdio":
		if cfg.AuthKind != "none" || cfg.Endpoint != "" || cfg.OAuthMode != "" || a.Images == nil {
			return nil, settingsError(protocol.CodeInvalidParams, "Choose an approved image.", "open")
		}
	case "http":
		if connection.ValidateEndpoint(cfg.Endpoint) != nil || cfg.RunnerRef != "" {
			return nil, settingsError(protocol.CodeInvalidParams, "Enter an HTTPS server URL.", "open")
		}
		switch cfg.AuthKind {
		case "oauth":
			if !retainDestination {
				preview := p.ConnectionPreviewParams
				preview.Endpoint, preview.OAuthMode = cfg.Endpoint, cfg.OAuthMode
				var err error
				options, err = a.discover(preview)
				if err != nil {
					return nil, err
				}
				if p.Digest != connectionDestination(cfg.Endpoint, a.callback(), options).Digest {
					return nil, settingsChanged()
				}
				if options.AuthMethod != "none" && p.ClientSecret == "" {
					return nil, settingsError(protocol.CodeInvalidParams, "Enter the client secret.", "open")
				}
				if options.AuthMethod == "none" && p.ClientSecret != "" {
					return nil, settingsError(protocol.CodeInvalidParams, "Choose how to send the client secret.", "open")
				}
				cfg.OAuthDigest = connection.OAuthDigest(options)
			}
		case "none", "bearer":
			if cfg.OAuthMode != "" {
				return nil, settingsChanged()
			}
		default:
			return nil, settingsError(protocol.CodeInvalidParams, "Choose a sign-in method.", "open")
		}
	default:
		return nil, settingsError(protocol.CodeInvalidParams, "Choose an HTTPS server or local image.", "open")
	}
	saved, err := a.server.cfg.ConnectionSignIn.Configure(a.ctx, cfg.Endpoint, options, p.ClientSecret, cfg.Disabled, func() (domain.Connection, error) {
		if cfg.Transport == "stdio" && !cfg.Disabled {
			actor, err := a.server.memberFor(a.ctx, a.actor)
			if err != nil {
				return domain.Connection{}, err
			}
			if err := a.Images.CheckImage(a.ctx, actor, cfg.RunnerRef); err != nil {
				return domain.Connection{}, err
			}
		}
		if err := a.check(a.ctx); err != nil {
			return domain.Connection{}, err
		}
		if update {
			return a.DB.UpdateConnection(a.ctx, a.actor, p.ID, p.Generation, cfg)
		}
		return a.DB.CreateConnection(a.ctx, a.actor, cfg)
	})
	if err != nil {
		return nil, err
	}
	if note, ok := a.ctx.Value(auditNoteKey{}).(*auditNote); ok {
		note.connectionID = saved.ID
	}
	if err := a.server.cfg.ConnectionSignIn.Reconcile(a.ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

func (a *settingsCall) catalog(p protocol.ConnectionCatalogParams) (any, error) {
	out := protocol.ConnectionCatalogResult{Tab: a.tab, Admin: a.admin}
	if p.RemovalOnly != a.removal || p.Entry != "" && (a.removal || p.ID != "" || len(p.Entry) > 256) {
		return nil, settingsChanged()
	}
	if p.ID != "" {
		c, err := a.DB.GetConnection(a.ctx, a.actor, p.ID)
		if err != nil {
			return nil, err
		}
		m, err := a.DB.GetConnectionMember(a.ctx, a.actor, c.ID, c.Generation)
		if err != nil {
			return nil, err
		}
		tools, err := a.tools(m)
		if err != nil {
			return nil, err
		}
		out.Tools, out.NextCursor, err = connectionPage(a.actor, []any{c.ID, c.Generation, m.Epoch, m.ListRevision}, tools, p.Cursor)
		if err != nil {
			return nil, err
		}
	} else {
		var requests []domain.ConnectionReviewRequest
		var err error
		if out.Admin {
			requests, err = a.DB.ListConnectionReviewRequests(a.ctx, a.actor)
			if err != nil {
				return nil, err
			}
		}
		configs, err := a.DB.ListConnections(a.ctx, a.actor)
		if err != nil {
			return nil, err
		}
		rows := make([]protocol.ConnectionRow, 0, len(configs))
		for _, c := range configs {
			row := protocol.ConnectionRow{ID: c.ID, Label: c.Label, Generation: c.Generation, Disabled: c.Disabled}
			if !c.Disabled {
				m, memberErr := a.DB.GetConnectionMember(a.ctx, a.actor, c.ID, c.Generation)
				if memberErr != nil {
					return nil, memberErr
				}
				row.Epoch = m.Epoch
				if !a.removal {
					row.SignedIn = m.State == "active"
					row.ListRevision = m.ListRevision
					if row.SignedIn && !m.ListedAt.IsZero() {
						targets, listErr := a.DB.ListConnectionTools(a.ctx, a.actor, m)
						if listErr != nil {
							return nil, listErr
						}
						for _, t := range targets {
							if t.ReviewRevision > 0 {
								row.Reviewed++
							} else {
								row.AwaitingReview++
							}
						}
					}
				}
			}
			if a.removal && row.Epoch == "" {
				continue
			}
			if !a.removal {
				row.Endpoint, row.ImageID, row.Transport, row.AuthKind, row.OAuthMode = c.Endpoint, c.RunnerRef, c.Transport, c.AuthKind, c.OAuthMode
				if c.AuthKind == "oauth" && (!c.Disabled || out.Admin) {
					options, oauthErr := a.server.cfg.ConnectionSignIn.OAuth(a.ctx, c)
					if oauthErr != nil {
						row.ConfigurationRequired = true
					} else {
						destination := connectionDestination(c.Endpoint, a.callback(), options)
						row.Destination = &destination
						if out.Admin {
							row.ClientID = options.ClientID
							row.AuthMethod = options.AuthMethod
							row.HasClientSecret = options.AuthMethod != "" && options.AuthMethod != "none"
						}
					}
				}
				for _, r := range requests {
					if r.Target.ConnectionID == c.ID && r.Target.Generation == c.Generation {
						row.Requests++
						if p.Entry == r.ID {
							out.Target = &protocol.ConnectionEntry{ConnectionID: c.ID, RequestID: r.ID, Action: "review"}
						}
					}
				}
			}
			rows = append(rows, row)
		}
		slices.SortFunc(rows, func(x, y protocol.ConnectionRow) int { return cmp.Compare(x.ID, y.ID) })
		out.Connections, out.NextCursor, err = connectionPage(a.actor, []any{a.removal, out.Admin}, rows, p.Cursor)
		if err != nil {
			return nil, err
		}
		if out.Admin && a.Images != nil {
			member, err := a.server.memberFor(a.ctx, a.actor)
			if err != nil {
				return nil, err
			}
			out.Images, err = a.Images.Images(a.ctx, member)
			if err != nil {
				out.Images = nil
				out.ImageError = settingsFailure(err)
			}
		}
	}
	if err := a.check(a.ctx); err != nil {
		return nil, err
	}
	return out, nil
}

func connectionPage[T any](actor domain.MemberID, revision []any, items []T, cursor string) ([]T, string, error) {
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode([]any{actor, revision, items}); err != nil {
		return nil, "", err
	}
	digest := hash.Sum(nil)
	start, size := 0, 0
	for i, item := range items {
		raw, err := json.Marshal(item)
		if err != nil {
			return nil, "", err
		}
		if i-start >= 50 || (i > start && size+len(raw) > 2<<20) {
			next := fmt.Sprintf("%x-%d", digest, i)
			if cursor == "" {
				return items[start:i], next, nil
			}
			if cursor == next {
				cursor = ""
			}
			start, size = i, 0
		}
		size += len(raw)
	}
	if cursor != "" {
		return nil, "", settingsChanged()
	}
	return items[start:], "", nil
}

func (a *settingsCall) tools(m domain.ConnectionMember) ([]protocol.ConnectionTool, error) {
	var defs map[string]connection.Tool
	var err error
	var targets []domain.ConnectionTarget
	if m.State == "active" && !m.ListedAt.IsZero() {
		targets, err = a.DB.ListConnectionTools(a.ctx, a.actor, m)
		if err != nil {
			return nil, err
		}
		if len(targets) > 0 {
			defs, err = a.fetch(m)
			if err != nil {
				return nil, err
			}
			targets, err = a.DB.ListConnectionTools(a.ctx, a.actor, m)
			if err != nil {
				return nil, err
			}
			if len(defs) != len(targets) {
				return nil, a.invalidate(m, settingsChanged())
			}
		}
	}
	var requests []domain.ConnectionReviewRequest
	if a.admin {
		requests, err = a.DB.ListConnectionReviewRequests(a.ctx, a.actor)
	} else {
		requests, err = a.DB.ListOwnConnectionReviewRequests(a.ctx, a.actor)
	}
	if err != nil {
		return nil, err
	}
	var tools []protocol.ConnectionTool
	for _, r := range requests {
		if (!a.admin && !m.ListedAt.IsZero()) || r.Target.ConnectionID != m.ConnectionID || r.Target.Generation != m.Generation {
			continue
		}
		var def connection.Tool
		if err := json.Unmarshal(r.Descriptor, &def); err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(r.Descriptor)) != r.Target.Pin || def.Name != r.Target.Name {
			return nil, settingsChanged()
		}
		tool := connectionDefinition(r.Target, def)
		tool.Shared, tool.RequestID, tool.ExpiresAt = a.admin, r.ID, r.ExpiresAt.UTC().Format(time.RFC3339)
		tools = append(tools, tool)
	}
	for _, target := range targets {
		def, ok := defs[target.Name]
		if !ok || def.Pin != target.Pin {
			return nil, a.invalidate(m, settingsChanged())
		}
		tool := connectionDefinition(target, def)
		if !a.admin {
			for _, r := range requests {
				if r.Target == target {
					tool.RequestID, tool.ExpiresAt = r.ID, r.ExpiresAt.UTC().Format(time.RFC3339)
				}
			}
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func connectionDefinition(target domain.ConnectionTarget, def connection.Tool) protocol.ConnectionTool {
	return protocol.ConnectionTool{Name: target.Name, Title: def.Title, Description: def.Description, InputSchemaText: string(def.InputSchema), OutputSchemaText: string(def.OutputSchema), AnnotationsText: string(def.Annotations), Pin: target.Pin, Class: target.Class, ToolRevision: target.ToolRevision, ReviewRevision: target.ReviewRevision, Reviewed: target.ReviewRevision != 0}
}

func (a *settingsCall) invalidate(m domain.ConnectionMember, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 5*time.Second)
	defer cancel()
	var err error
	var auth *connection.AuthError
	var remote *connection.Error
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	signIn := errors.As(cause, &remote) && remote.StatusCode == 401
	if errors.As(cause, &auth) {
		// A refresh failure can wrap the resource's original challenge.
		signIn = auth.NeedsSignIn || auth.Operation == "request" && auth.StatusCode == 401
	}
	if signIn {
		err = a.DB.ConnectionNeedsSignIn(ctx, a.actor, m)
		cause = settingsError(protocol.CodeInvalidState, "Sign in again.", "sign_in")
	} else {
		err = a.DB.InvalidateConnectionTools(ctx, a.actor, m)
	}
	return errors.Join(cause, err)
}

func (a *settingsCall) fetch(m domain.ConnectionMember) (map[string]connection.Tool, error) {
	check := func(ctx context.Context) error {
		if err := a.check(ctx); err != nil {
			return err
		}
		current, err := a.DB.GetConnectionMember(ctx, a.actor, m.ConnectionID, m.Generation)
		if err != nil {
			return err
		}
		if current.Epoch != m.Epoch || current.ListRevision != m.ListRevision || current.State != "active" {
			return settingsChanged()
		}
		return nil
	}
	defs, err := a.List(a.ctx, m, check)
	if err != nil {
		return nil, a.invalidate(m, err)
	}
	if err := check(a.ctx); err != nil {
		return nil, err
	}
	byName := make(map[string]connection.Tool, len(defs))
	for _, def := range defs {
		byName[def.Name] = def
	}
	return byName, nil
}

func (a *settingsCall) publish(p protocol.ConnectionRefreshParams) (domain.ConnectionMember, map[string]connection.Tool, error) {
	m, err := a.DB.GetConnectionMember(a.ctx, a.actor, p.ID, p.Generation)
	if err != nil {
		return m, nil, err
	}
	if m.State != "active" || m.Epoch != p.Epoch || m.Epoch == "" {
		return m, nil, settingsChanged()
	}
	defs, err := a.fetch(m)
	if err != nil {
		return m, nil, err
	}
	tools := make([]domain.ConnectionTool, 0, len(defs))
	for _, def := range defs {
		tools = append(tools, domain.ConnectionTool{Name: def.Name, Pin: def.Pin})
	}
	slices.SortFunc(tools, func(x, y domain.ConnectionTool) int { return cmp.Compare(x.Name, y.Name) })
	updated, err := a.DB.ReplaceConnectionTools(a.ctx, a.actor, m, tools)
	if err != nil {
		return m, nil, a.invalidate(m, err)
	}
	return updated, defs, nil
}

func (a *settingsCall) refresh(p protocol.ConnectionRefreshParams) (any, error) {
	_, _, err := a.publish(p)
	return struct{}{}, err
}

func (a *settingsCall) review(p protocol.ConnectionReviewParams) (any, error) {
	if _, err := a.resolve(p.ID, p.Generation); err != nil {
		return nil, err
	}
	if a.method == protocol.MethodConnectionReviewWithdraw {
		if p.RequestID == "" {
			return nil, settingsChanged()
		}
		own, err := a.DB.ListOwnConnectionReviewRequests(a.ctx, a.actor)
		if err != nil {
			return nil, err
		}
		for _, r := range own {
			if r.ID == p.RequestID && matchesDefinition(p, r.Target) && p.Epoch == r.Target.Epoch {
				if err := a.check(a.ctx); err != nil {
					return nil, err
				}
				return struct{}{}, a.DB.WithdrawConnectionReview(a.ctx, a.actor, r.ID)
			}
		}
		return nil, settingsChanged()
	}
	request := a.method == protocol.MethodConnectionReviewRequest
	if request && (!p.Consent || p.RequestID != "" || p.ReviewRevision != 0) {
		return nil, settingsError(protocol.CodeInvalidParams, "Confirm sharing this definition.", "review")
	}
	if !request && p.Class != "write" && p.Class != "read" {
		return nil, settingsError(protocol.CodeInvalidParams, "Choose Read or Write.", "review")
	}
	var m domain.ConnectionMember
	var target domain.ConnectionTarget
	var descriptor []byte
	if p.RequestID != "" {
		shared, err := a.DB.ListConnectionReviewRequests(a.ctx, a.actor)
		if err != nil {
			return nil, err
		}
		for _, r := range shared {
			if r.ID == p.RequestID && r.ExpiresAt.After(time.Now()) && fmt.Sprintf("%x", sha256.Sum256(r.Descriptor)) == p.Pin {
				target = r.Target
				break
			}
		}
	} else {
		updated, defs, err := a.publish(p.ConnectionRefreshParams)
		if err != nil {
			return nil, err
		}
		m = updated
		descriptor, err = defs[p.Name].Descriptor()
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(descriptor)) != p.Pin {
			return nil, settingsChanged()
		}
		targets, err := a.DB.ListConnectionTools(a.ctx, a.actor, m)
		if err != nil {
			return nil, err
		}
		for _, t := range targets {
			if t.Name == p.Name {
				target = t
				break
			}
		}
	}
	if !matchesDefinition(p, target) {
		return nil, settingsChanged()
	}
	if err := a.check(a.ctx); err != nil {
		return nil, err
	}
	if request {
		members, err := a.server.cfg.Store.ListMembers(a.ctx)
		if err != nil {
			return nil, err
		}
		var reviewers []domain.MemberID
		for _, member := range members {
			if !member.Pending && member.Role == domain.RoleSuperAdmin && a.access(a.ctx, member.ID) {
				reviewers = append(reviewers, member.ID)
			}
		}
		if checkErr := a.check(a.ctx); checkErr != nil {
			return nil, checkErr
		}
		_, err = a.DB.RequestConnectionReview(a.ctx, a.actor, m, target, descriptor, reviewers)
		var conflict *domain.ConnectionError
		if errors.As(err, &conflict) && conflict.Reason == "no_reviewer" {
			return nil, settingsError(protocol.CodeInvalidState, "No super admin is available to review this tool.", "alternative")
		}
		if err == nil {
			select {
			case a.ReviewRequested <- struct{}{}:
			default:
			}
		}
		return struct{}{}, err
	}
	_, err := a.DB.ReviewConnectionTool(a.ctx, a.actor, m, target, p.RequestID, p.Class)
	return struct{}{}, err
}

func matchesDefinition(p protocol.ConnectionReviewParams, t domain.ConnectionTarget) bool {
	return t.ConnectionID == p.ID && t.Generation == p.Generation && t.Name == p.Name && t.Pin == p.Pin && t.ToolRevision == p.ToolRevision && t.ReviewRevision == p.ReviewRevision
}
