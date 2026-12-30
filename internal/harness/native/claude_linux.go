package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
	wirejson "github.com/segmentio/encoding/json"
)

var (
	errClaude     = errors.New("unsupported or incomplete Claude history")
	claudeProject = regexp.MustCompile("^/[a-zA-Z0-9-]+(/[a-zA-Z0-9-]+)*$")
	claudeChild   = regexp.MustCompile("^agent(-[a-zA-Z0-9]+)?[.]jsonl$")
	claudeEdit    = regexp.MustCompile("^[a-zA-Z0-9_-]+@v[1-9][0-9]*$")
)

type ClaudeHistory map[string][]byte

func claudePaths(id, cwd string) (string, string, error) {
	p, _ := harness.Lookup("claude")
	if !p.ConversationID.MatchString(id) || !claudeProject.MatchString(cwd) {
		return "", "", errClaude
	}
	return path.Join(p.Conversations[0], strings.ReplaceAll(cwd, "/", "-"), id), path.Join(p.Conversations[1], id), nil
}

// CaptureClaude requires an independently identified session in a frozen private home.
func CaptureClaude(home *os.Root, id, cwd string) (ClaudeHistory, error) {
	base, edits, err := claudePaths(id, cwd)
	if err != nil {
		return nil, err
	}
	if err = checkDir(home, path.Dir(base), nil); err != nil {
		return nil, err
	}
	names := []string{base + ".jsonl"}
	for _, dir := range []string{base, base + "/subagents", edits} {
		if err = checkDir(home, dir, nil); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		entries, err := fs.ReadDir(home.FS(), dir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if dir == base && e.Name() == "subagents" && e.IsDir() {
				continue
			}
			if dir == base || len(names) >= 1024 {
				return nil, errClaude
			}
			names = append(names, path.Join(dir, e.Name()))
		}
	}
	h := ClaudeHistory{}
	remaining := int64(maxHistory)
	for _, name := range names {
		if !claudeFile(name, base, edits) {
			return nil, errClaude
		}
		info, err := home.Lstat(name)
		if err != nil {
			return nil, err
		}
		remaining -= info.Size()
		if remaining < 0 || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return nil, errClaude
		}
		data, err := home.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != info.Size() {
			return nil, errClaude
		}
		h[name] = data
	}
	if !h.validClaude(base, edits, id, cwd) {
		return nil, errClaude
	}
	return h, nil
}

func claudeFile(name, base, edits string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	switch path.Dir(name) {
	case edits:
		return claudeEdit.MatchString(path.Base(name))
	case base + "/subagents":
		return claudeChild.MatchString(path.Base(name))
	}
	return name == base+".jsonl"
}

const claudeVersion = "2.1.358"

var (
	claudeHash  = regexp.MustCompile("^[0-9a-f]{64}$")
	claudeModel = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$")
)

// Exact tags matter here. For instance, sessionId and session_id may both
// be present. Check duplicate names in the original line before decoding.
func claudeDecode(data []byte, out any) bool {
	rest, err := wirejson.Parse(data, out, wirejson.DisallowUnknownFields|wirejson.DontMatchCaseInsensitiveStructFields)
	return err == nil && len(bytes.TrimSpace(rest)) == 0
}

type claudeKind struct {
	Type string `json:"type"`
}

type claudeEntry struct {
	claudeKind
	SessionID string `json:"sessionId"`
}

type claudeNode struct {
	claudeEntry
	Session    json.RawMessage `json:"session_id"`
	UUID       string          `json:"uuid"`
	Parent     json.RawMessage `json:"parentUuid"`
	CWD        string          `json:"cwd"`
	Version    string          `json:"version"`
	Sidechain  *bool           `json:"isSidechain"`
	Agent      string          `json:"agentId"`
	Timestamp  time.Time       `json:"timestamp"`
	UserType   string          `json:"userType"`
	Branch     string          `json:"gitBranch"`
	Entrypoint string          `json:"entrypoint"`
	Slug       string          `json:"slug"`
}

type claudeLog struct {
	id, cwd, child                             string
	uuid                                       *regexp.Regexp
	seen                                       map[string]bool
	leaf, prompt, snapshot, queued, permission string
	shape, request, model                      string
	tail, blobs                                []string
	reply, last, environment                   string
	tools                                      map[string]claudeTool
	messages                                   int
	extraSnapshot, enqueued, dequeue           bool
}

func (l *claudeLog) node(n claudeNode) bool {
	if n.SessionID != l.id || len(n.Session) > 0 && string(n.Session) != `"`+l.id+`"` || n.CWD != l.cwd ||
		n.Version != "" && n.Version != claudeVersion || !l.uuid.MatchString(n.UUID) || l.seen[n.UUID] ||
		n.Sidechain == nil || *n.Sidechain != (l.child != "") {
		return false
	}
	if l.child != "" {
		expected := "agent.jsonl"
		if n.Agent != "" {
			expected = "agent-" + n.Agent + ".jsonl"
		}
		if l.child != expected {
			return false
		}
	} else if n.Agent != "" {
		return false
	}
	var parent string
	if l.leaf == "" {
		if string(n.Parent) != "null" {
			return false
		}
	} else if json.Unmarshal(n.Parent, &parent) != nil || parent != l.leaf {
		return false
	}
	l.seen[n.UUID] = true
	l.leaf = n.UUID
	return true
}

type claudeText struct {
	Text string `json:"text"`
	Type string `json:"type"`
}

func claudeBlocks(blocks []claudeText) bool {
	for _, b := range blocks {
		if b.Type != "text" || b.Text == "" {
			return false
		}
	}
	return len(blocks) > 0
}

type claudeUsage struct {
	Input   uint64 `json:"input_tokens"`
	Output  uint64 `json:"output_tokens"`
	Created uint64 `json:"cache_creation_input_tokens"`
	Read    uint64 `json:"cache_read_input_tokens"`
	Details struct {
		Thinking uint64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	Tools struct {
		Searches uint64 `json:"web_search_requests"`
		Fetches  uint64 `json:"web_fetch_requests"`
	} `json:"server_tool_use"`
	Tier  string `json:"service_tier"`
	Cache struct {
		Hour    uint64 `json:"ephemeral_1h_input_tokens"`
		Minutes uint64 `json:"ephemeral_5m_input_tokens"`
	} `json:"cache_creation"`
	Geo        string            `json:"inference_geo"`
	Iterations []json.RawMessage `json:"iterations"`
	Speed      string            `json:"speed"`
	Credit     json.RawMessage   `json:"fallback_credit"`
}

func (l *claudeLog) message(line []byte, user bool) bool {
	var content json.RawMessage
	if user {
		var r struct {
			claudeNode
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Prompt     string `json:"promptId"`
			Permission string `json:"permissionMode"`
			Origin     struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Source      string          `json:"promptSource"`
			Sent        uint64          `json:"sentAtMs"`
			RowSource   string          `json:"rowSource"`
			TurnOrigin  string          `json:"turnOrigin"`
			TurnPrompt  string          `json:"turnPromptId"`
			Attribution json.RawMessage `json:"turnAttributionKey"`
			Position    struct {
				Prompt uint64 `json:"promptIndex"`
				Turn   uint64 `json:"turnIndex"`
			} `json:"turnPosition"`
		}
		if !claudeDecode(line, &r) || !l.node(r.claudeNode) || l.messages%2 != 0 ||
			r.Message.Role != "user" ||
			l.snapshot != "" && l.snapshot != r.UUID || r.Prompt != "" && !l.uuid.MatchString(r.Prompt) ||
			r.TurnPrompt != "" && r.TurnPrompt != r.Prompt || r.Permission != "" && r.Permission != "default" && r.Permission != "auto" ||
			l.permission != "" && l.permission != r.Permission || r.Origin.Kind != "" && r.Origin.Kind != "human" ||
			r.Source != "" && r.Source != "typed" && r.Source != "sdk" || r.RowSource != "" && r.RowSource != "local" ||
			r.TurnOrigin != "" && r.TurnOrigin != "human" && r.TurnOrigin != "sdk" {
			return false
		}
		if l.enqueued && !l.dequeue {
			return false
		}
		if l.enqueued && l.queued == "" {
			if r.Version != claudeVersion || r.Entrypoint != "sdk-ts" || r.Source != "sdk" ||
				r.TurnOrigin != "human" || r.Origin.Kind != "human" || string(r.Attribution) != `"`+r.UUID+`"` {
				return false
			}
		} else if len(r.Attribution) != 0 {
			return false
		}
		l.permission = r.Permission
		l.snapshot = ""
		l.extraSnapshot = false
		content = r.Message.Content
	} else {
		var r struct {
			claudeNode
			Message struct {
				Role     string          `json:"role"`
				Content  json.RawMessage `json:"content"`
				ID       string          `json:"id"`
				Type     string          `json:"type"`
				Model    string          `json:"model"`
				Stop     string          `json:"stop_reason"`
				Sequence string          `json:"stop_sequence"`
				Details  json.RawMessage `json:"stop_details"`
				Usage    claudeUsage     `json:"usage"`
			} `json:"message"`
			RequestID  string `json:"requestId"`
			Ref        string `json:"requestRef"`
			Classifier string `json:"serverClassifierRequest"`
			Block      uint64 `json:"apiBlockIndex"`
			Model      string `json:"requestedModel"`
			Cache      string `json:"promptCacheRequested"`
			Effort     string `json:"effort"`
			TurnEffort string `json:"perTurnEffort"`
			By         string `json:"madeBy"`
		}
		if !claudeDecode(line, &r) || !l.node(r.claudeNode) || l.messages%2 != 1 ||
			r.Message.Role != "assistant" || r.Message.Type != "" && r.Message.Type != "message" ||
			r.Message.Stop != "" && r.Message.Stop != "end_turn" || r.By != "" && r.By != "model" ||
			r.Classifier != "" && !l.uuid.MatchString(r.Classifier) || l.shape != "" && l.request == "" || r.Ref != l.request || r.Model != l.model {
			return false
		}
		u := r.Message.Usage
		if u.Tools.Searches != 0 || u.Tools.Fetches != 0 || len(u.Iterations) != 0 ||
			len(u.Credit) > 0 && string(u.Credit) != "null" || len(r.Message.Details) > 0 && string(r.Message.Details) != "null" {
			return false
		}
		l.request = ""
		content = r.Message.Content
	}
	l.messages++
	var text string
	var blocks []claudeText
	if json.Unmarshal(content, &text) == nil {
		blocks = []claudeText{{Type: "text", Text: text}}
	} else if !claudeDecode(content, &blocks) {
		return false
	}
	if user {
		if l.enqueued {
			if len(blocks) != 1 || l.queued != text {
				return false
			}
			text = blocks[0].Text
			l.queued, l.enqueued, l.dequeue = "", false, false
		}
		l.prompt = text
	} else {
		l.reply = claudeDigest(map[string]any{"role": "assistant", "content": blocks})
	}
	return claudeBlocks(blocks)
}

func (l *claudeLog) add(line []byte) bool {
	var header claudeEntry
	if !exactFields(json.NewDecoder(bytes.NewReader(line)), 14, func(key string) bool { return key != "" }) ||
		json.Unmarshal(line, &header) != nil {
		return false
	}
	if header.Type == "user" || header.Type == "assistant" {
		return l.message(line, header.Type == "user")
	}
	if l.child != "" {
		return false
	}
	if header.Type == "file-history-snapshot" {
		var r struct {
			Type     string `json:"type"`
			ID       string `json:"messageId"`
			Snapshot struct {
				ID        string    `json:"messageId"`
				Backups   *struct{} `json:"trackedFileBackups"`
				Timestamp time.Time `json:"timestamp"`
			} `json:"snapshot"`
			Update *bool `json:"isSnapshotUpdate"`
		}
		if !claudeDecode(line, &r) || !l.uuid.MatchString(r.ID) || r.ID != r.Snapshot.ID ||
			r.Snapshot.Backups == nil || r.Snapshot.Timestamp.IsZero() || r.Update == nil || *r.Update || l.seen[r.ID] || l.messages%2 != 0 {
			return false
		}
		// A positional prompt can emit an initial empty snapshot before
		// the one that names the user message.
		if l.snapshot != "" && (l.snapshot == r.ID || l.extraSnapshot) {
			return false
		}
		l.extraSnapshot = l.snapshot != ""
		l.snapshot = r.ID
		return true
	}
	if header.SessionID != l.id {
		return false
	}
	switch header.Type {
	case "mode":
		var r struct {
			claudeEntry
			Mode string `json:"mode"`
		}
		return claudeDecode(line, &r) && r.Mode == "normal"
	case "permission-mode":
		var r struct {
			claudeEntry
			Mode string `json:"permissionMode"`
		}
		if !claudeDecode(line, &r) || r.Mode != "default" && r.Mode != "auto" || l.permission != "" && l.permission != r.Mode {
			return false
		}
		l.permission = r.Mode
		return true
	case "atis-latch":
		var r struct {
			claudeEntry
			ATIS *string `json:"atis"`
		}
		return claudeDecode(line, &r) && r.ATIS != nil && *r.ATIS == ""
	case "api-request-route":
		var r struct {
			claudeEntry
			Provider   string `json:"provider"`
			Credential string `json:"credential"`
		}
		return claudeDecode(line, &r) && r.Provider == "customEndpoint" && (r.Credential == "key" || r.Credential == "token")
	case "queue-operation":
		var r struct {
			claudeEntry
			Op        string          `json:"operation"`
			Timestamp time.Time       `json:"timestamp"`
			Content   json.RawMessage `json:"content"`
		}
		if !claudeDecode(line, &r) || r.Timestamp.IsZero() {
			return false
		}
		if r.Op == "enqueue" && !l.enqueued && l.messages%2 == 0 {
			if len(r.Content) > 0 && (json.Unmarshal(r.Content, &l.queued) != nil || l.queued == "") {
				return false
			}
			l.enqueued = true
			return true
		}
		if r.Op == "dequeue" && l.enqueued && !l.dequeue && len(r.Content) == 0 {
			l.dequeue = true
			return true
		}
		return false
	case "attachment":
		var r struct {
			claudeNode
			Attachment json.RawMessage `json:"attachment"`
			Rendered   []struct {
				Content string `json:"content"`
			} `json:"rendered"`
			Role   string `json:"renderedRole"`
			Beside bool   `json:"renderedBesideToolResult"`
		}
		if !claudeDecode(line, &r) || r.Version != claudeVersion || l.messages == 0 || !l.node(r.claudeNode) ||
			r.Role != "" && r.Role != "system" && r.Role != "user" || !l.attachment(r.Attachment) {
			return false
		}
		var kind claudeKind
		if json.Unmarshal(r.Attachment, &kind) != nil {
			return false
		}
		if kind.Type == "environment" && l.messages > 1 {
			if l.messages%2 != 1 || l.request != "" || len(l.tail) == 0 || len(l.blobs) != 0 || l.environment != "" ||
				r.Role != "system" || len(r.Rendered) != 1 || r.Beside {
				return false
			}
			text, open := strings.CutPrefix(r.Rendered[0].Content, "<system-reminder>\n")
			text, close := strings.CutSuffix(text, "\n</system-reminder>")
			if !open || !close || text == "" {
				return false
			}
			l.environment = text
		}
		return true
	case "system":
		var r struct {
			claudeNode
			Subtype  string `json:"subtype"`
			Duration uint64 `json:"durationMs"`
			Count    uint64 `json:"messageCount"`
			Meta     bool   `json:"isMeta"`
		}
		return claudeDecode(line, &r) && r.Version == claudeVersion && l.messages > 0 && l.messages%2 == 0 &&
			l.node(r.claudeNode) && r.Subtype == "turn_duration" && !r.Meta && r.Count > 0
	case "last-prompt":
		var r struct {
			claudeEntry
			Prompt string `json:"lastPrompt"`
			Leaf   string `json:"leafUuid"`
		}
		if !claudeDecode(line, &r) || r.Leaf == "" || r.Leaf != l.leaf || r.Prompt == "" || r.Prompt != l.prompt || l.messages%2 != 0 {
			return false
		}
		l.last = r.Leaf
		return true
	case "cost-state":
		var r struct {
			claudeEntry
			Total             float64 `json:"totalCostUSD"`
			API               uint64  `json:"totalAPIDuration"`
			APIWithoutRetries uint64  `json:"totalAPIDurationWithoutRetries"`
			Tools             uint64  `json:"totalToolDuration"`
			Added             uint64  `json:"totalLinesAdded"`
			Removed           uint64  `json:"totalLinesRemoved"`
			Duration          uint64  `json:"totalDuration"`
			Start             uint64  `json:"startTime"`
			Unknown           bool    `json:"hasUnknownModelCost"`
			Usage             map[string]struct {
				Input    uint64  `json:"inputTokens"`
				Output   uint64  `json:"outputTokens"`
				Thinking uint64  `json:"thinkingTokens"`
				Read     uint64  `json:"cacheReadInputTokens"`
				Created  uint64  `json:"cacheCreationInputTokens"`
				Minutes  uint64  `json:"cacheCreationEphemeral5mInputTokens"`
				Hour     uint64  `json:"cacheCreationEphemeral1hInputTokens"`
				Search   uint64  `json:"webSearchRequests"`
				Cost     float64 `json:"costUSD"`
			} `json:"modelUsage"`
		}
		if !claudeDecode(line, &r) || r.Tools != 0 || r.Added != 0 || r.Removed != 0 || len(r.Usage) != 1 {
			return false
		}
		u, ok := r.Usage[l.model]
		return ok && u.Search == 0
	case "api-request-shape", "api-request-blob", "api-request":
		return l.api(line, header.Type)
	}
	return false
}

// Claude references both inline messages and stored blobs by the hash
// of their JSON with sorted object keys and unescaped HTML characters.
func claudeDigest(value any) string {
	if raw, ok := value.(json.RawMessage); ok {
		value = nil
		if json.Unmarshal(raw, &value) != nil {
			return ""
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return ""
	}
	digest := sha256.Sum256(bytes.TrimSuffix(b.Bytes(), []byte{10}))
	return hex.EncodeToString(digest[:])
}

func (l *claudeLog) api(line []byte, kind string) bool {
	if l.messages%2 != 1 || l.request != "" {
		return false
	}
	type request struct {
		claudeEntry
		Version   string    `json:"version"`
		Timestamp time.Time `json:"timestamp"`
		Hash      string    `json:"shapeHash"`
	}
	switch kind {
	case "api-request-shape":
		var r struct {
			request
			Shape json.RawMessage `json:"shape"`
		}
		var shape struct {
			System []claudeText `json:"system"`
			Tools  []claudeTool `json:"tools"`
		}
		if !claudeDecode(line, &r) || r.Version != claudeVersion || r.Timestamp.IsZero() ||
			l.shape != "" || r.Hash == "" || !claudeDecode(r.Shape, &shape) || !claudeBlocks(shape.System) || claudeDigest(r.Shape) != r.Hash {
			return false
		}
		l.tools = make(map[string]claudeTool)
		for _, t := range shape.Tools {
			if !t.valid() || l.tools[t.Name].Name != "" {
				return false
			}
			if !t.Deferred {
				l.tools[t.Name] = t
			}
		}
		l.shape = r.Hash
		return true
	case "api-request-blob":
		var r struct {
			claudeEntry
			Hash    string          `json:"hash"`
			Message json.RawMessage `json:"message"`
		}
		var message struct {
			Role    string       `json:"role"`
			Content []claudeText `json:"content"`
			Output  struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
		}
		if !claudeDecode(line, &r) || !claudeDecode(r.Message, &message) || !claudeBlocks(message.Content) ||
			r.Hash == "" || claudeDigest(r.Message) != r.Hash {
			return false
		}
		if l.environment != "" {
			// On resume the user prompt is inline and the changed environment is a separate message.
			if r.Hash != claudeDigest(map[string]any{"role": "system", "content": []claudeText{{Type: "text", Text: l.environment}}}) {
				return false
			}
			l.blobs = append(l.blobs, claudeDigest(map[string]any{"role": "user", "content": []claudeText{{Type: "text", Text: l.prompt}}}))
			l.environment = ""
		} else if len(l.blobs) == 0 {
			if message.Role != "user" || message.Content[len(message.Content)-1].Text != l.prompt {
				return false
			}
		} else if len(l.blobs) != 1 || message.Role != "system" {
			return false
		}
		l.blobs = append(l.blobs, r.Hash)
		return true
	}
	var r struct {
		request
		ID     string `json:"id"`
		Source string `json:"querySource"`
		Params struct {
			Model     string   `json:"model"`
			Betas     []string `json:"betas"`
			MaxTokens uint64   `json:"max_tokens"`
			Thinking  struct {
				Type    string `json:"type"`
				Display string `json:"display"`
			} `json:"thinking"`
			Context struct {
				Edits []struct {
					Type string `json:"type"`
					Keep string `json:"keep"`
				} `json:"edits"`
			} `json:"context_management"`
			Output struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
		} `json:"params"`
		Thread claudeKind `json:"thread"`
		Echo   bool       `json:"echoWireToolInputs"`
		Keep   uint64     `json:"keep"`
		Tail   []string   `json:"tail"`
		Cache  []struct {
			Path  []any      `json:"path"`
			Value claudeKind `json:"value"`
		} `json:"cacheControl"`
		Digest string `json:"requestDigest"`
	}
	if !claudeDecode(line, &r) || r.Version != claudeVersion || r.Timestamp.IsZero() || !l.uuid.MatchString(r.ID) ||
		l.seen[r.ID] || r.Hash == "" || r.Hash != l.shape || !claudeHash.MatchString(r.Digest) || r.Source != "sdk" && r.Source != "repl_main_thread" ||
		l.environment != "" || r.Thread.Type != "none" || r.Echo || r.Keep != 0 || l.prompt == "" ||
		!claudeModel.MatchString(r.Params.Model) || l.model != "" && r.Params.Model != l.model {
		return false
	}
	if r.Params.Thinking.Type != "adaptive" || r.Params.Thinking.Display != "updates" && r.Params.Thinking.Display != "omitted" {
		return false
	}
	for _, edit := range r.Params.Context.Edits {
		if edit.Type != "clear_thinking_20251015" || edit.Keep != "all" {
			return false
		}
	}
	l.seen[r.ID] = true
	if len(l.tail) > 0 {
		l.tail = append(l.tail, l.reply)
	}
	if len(l.blobs) == 0 {
		l.blobs = append(l.blobs, claudeDigest(map[string]any{"role": "user", "content": []claudeText{{Type: "text", Text: l.prompt}}}))
	}
	l.tail = append(l.tail, l.blobs...)
	if !slices.Equal(l.tail, r.Tail) {
		return false
	}
	l.blobs = nil
	for _, c := range r.Cache {
		p := c.Path
		if c.Value.Type != "ephemeral" {
			return false
		}
		switch {
		case len(p) == 2 && p[0] == "system" && (p[1] == float64(0) || p[1] == float64(1)):
		case len(p) == 4 && p[0] == "messages" && p[2] == "content":
			msg, ok := p[1].(float64)
			block, valid := p[3].(float64)
			if !ok || msg != float64(len(l.tail)-1) || !valid || block < 0 || float64(int(block)) != block {
				return false
			}
		default:
			return false
		}
	}
	l.request = r.ID
	l.model = r.Params.Model
	return true
}

func (h ClaudeHistory) validClaude(base, edits, id, cwd string) bool {
	if len(h) > 1024 || len(h[base+".jsonl"]) == 0 {
		return false
	}
	p, _ := harness.Lookup("claude")
	remaining := maxHistory
	for name, data := range h {
		remaining -= len(data)
		if remaining < 0 || !claudeFile(name, base, edits) {
			return false
		}
		if path.Dir(name) == edits {
			continue
		}
		if !utf8.Valid(data) || !bytes.HasSuffix(data, []byte{10}) {
			return false
		}
		log := claudeLog{id: id, cwd: cwd, uuid: p.ConversationID, seen: map[string]bool{}}
		if name != base+".jsonl" {
			log.child = path.Base(name)
		}
		for line := range bytes.SplitSeq(data[:len(data)-1], []byte{10}) {
			if !log.add(line) {
				return false
			}
		}
		if log.messages == 0 || log.messages%2 != 0 || log.snapshot != "" || log.enqueued ||
			log.request != "" || len(log.blobs) != 0 || len(log.tools) != 0 || log.shape != "" && log.last != log.leaf {
			return false
		}
	}
	return true
}

// Digest binds the entire file set to the frozen record.
func (h ClaudeHistory) Digest() [32]byte {
	data, _ := json.Marshal(h)
	return sha256.Sum256(data)
}

// RestoreClaude requires a fresh private home. Discard it on any failure.
func (h ClaudeHistory) RestoreClaude(home *os.Root, id, cwd string, digest [32]byte) error {
	base, edits, err := claudePaths(id, cwd)
	if err != nil || !h.validClaude(base, edits, id, cwd) || h.Digest() != digest {
		return errClaude
	}
	dirs := restoreDirs{}
	for _, dir := range []string{path.Dir(base), edits} {
		if err = checkDir(home, dir, dirs); err != nil {
			return err
		}
		entries, readErr := fs.ReadDir(home.FS(), dir)
		if readErr != nil {
			return readErr
		}
		if len(entries) != 0 {
			return errClaude
		}
	}
	for name, data := range h {
		if err = checkDir(home, path.Dir(name), dirs); err != nil {
			return err
		}
		f, err := home.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return dirs.sync(home)
}
