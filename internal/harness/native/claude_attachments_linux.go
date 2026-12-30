package native

import (
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"
)

// These are descriptions recorded with a text prompt, never tool calls.
type claudeTool struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Input       claudeSchema `json:"input_schema"`
	Deferred    bool         `json:"defer_loading"`
}

type claudeSchema struct {
	Schema        string                  `json:"$schema"`
	Type          string                  `json:"type"`
	Description   string                  `json:"description"`
	Properties    map[string]claudeSchema `json:"properties"`
	Required      []string                `json:"required"`
	Items         *claudeSchema           `json:"items"`
	PropertyNames *claudeSchema           `json:"propertyNames"`
	Additional    json.RawMessage         `json:"additionalProperties"`
	Enum          []string                `json:"enum"`
	Pattern       string                  `json:"pattern"`
	Default       json.RawMessage         `json:"default"`
	Minimum       float64                 `json:"minimum"`
	Maximum       float64                 `json:"maximum"`
	ExclusiveMin  float64                 `json:"exclusiveMinimum"`
	MaxLength     uint64                  `json:"maxLength"`
	MaxItems      uint64                  `json:"maxItems"`
	MinItems      uint64                  `json:"minItems"`
}

func (s claudeSchema) valid(properties []string) bool {
	switch s.Type {
	case "", "number", "integer", "boolean", "string", "object", "array":
	default:
		return false
	}
	if s.Schema != "" && s.Schema != "https://json-schema.org/draft/2020-12/schema" ||
		s.Items != nil && !s.Items.valid(properties) || s.PropertyNames != nil && !s.PropertyNames.valid(properties) {
		return false
	}
	if len(s.Default) != 0 && string(s.Default) != "false" && string(s.Default) != "5" {
		return false
	}
	if len(s.Additional) != 0 && string(s.Additional) != "false" {
		var child claudeSchema
		if !claudeDecode(s.Additional, &child) || child.Type == "" || !child.valid(properties) {
			return false
		}
	}
	for k, prop := range s.Properties {
		if !slices.Contains(properties, k) || !prop.valid(properties) {
			return false
		}
	}
	for _, name := range s.Required {
		if _, ok := s.Properties[name]; !ok {
			return false
		}
	}
	return true
}

var claudeToolProperties = map[string][]string{
	"Agent":                   {"description", "effort", "isolation", "model", "prompt", "run_in_background", "subagent_type"},
	"AskUserQuestion":         {"annotations", "answers", "description", "header", "label", "metadata", "multiSelect", "notes", "options", "preview", "question", "questions", "source"},
	"Bash":                    {"command", "dangerouslyDisableSandbox", "description", "run_in_background", "timeout"},
	"Edit":                    {"file_path", "new_string", "old_string", "replace_all"},
	"ListAgents":              {"channel", "cursor", "q"},
	"Read":                    {"allow_large", "file_path", "limit", "offset", "pages"},
	"ReportFindings":          {"branch", "category", "failure_scenario", "file", "findings", "level", "line", "outcome", "severity", "short_summary", "summary", "verdict"},
	"ScheduleWakeup":          {"delaySeconds", "noop", "prompt", "reason", "stop"},
	"Skill":                   {"args", "skill"},
	"ToolSearch":              {"max_results", "query"},
	"Workflow":                {"args", "description", "name", "resumeFromRunId", "script", "scriptPath", "title"},
	"DeferredToolPlaceholder": {},
	"Write":                   {"content", "file_path"},
}

func (t claudeTool) valid() bool {
	properties, ok := claudeToolProperties[t.Name]
	if !ok || t.Deferred != (t.Name == "DeferredToolPlaceholder") || !t.Deferred && t.Description == "" {
		return false
	}
	return t.Input.Type == "object" && t.Input.Properties != nil && t.Input.valid(properties)
}

func (l *claudeLog) attachment(data []byte) bool {
	var header claudeKind
	if json.Unmarshal(data, &header) != nil {
		return false
	}
	switch header.Type {
	case "environment":
		var a struct {
			claudeKind
			Snapshot struct {
				Directory string   `json:"workingDirectory"`
				Other     []string `json:"additionalWorkingDirectories"`
				Worktree  bool     `json:"isWorktree"`
				Git       bool     `json:"isGitRepo"`
				Platform  string   `json:"platform"`
				Shell     string   `json:"shell"`
				OS        string   `json:"osVersion"`
				NoTools   bool     `json:"hasNoTools"`
			} `json:"snapshot"`
		}
		return claudeDecode(data, &a) && a.Snapshot.Directory == l.cwd && len(a.Snapshot.Other) == 0 && a.Snapshot.Platform == "linux"
	case "model":
		var a struct {
			claudeKind
			Identity struct {
				ID     string `json:"modelId"`
				Name   string `json:"marketingName"`
				Cutoff string `json:"knowledgeCutoff"`
			} `json:"identity"`
			Text string `json:"text"`
		}
		return claudeDecode(data, &a) && claudeModel.MatchString(a.Identity.ID) && a.Text != ""
	case "date":
		var a struct {
			claudeKind
			Date string `json:"date"`
		}
		if !claudeDecode(data, &a) {
			return false
		}
		_, err := time.Parse(time.DateOnly, a.Date)
		return err == nil
	case "session_context":
		var a struct {
			claudeKind
			Context *struct {
				Git string `json:"gitStatus"`
			} `json:"context"`
		}
		return claudeDecode(data, &a) && a.Context != nil
	case "total_tokens_reminder":
		var a struct {
			claudeKind
			Text string `json:"text"`
		}
		return claudeDecode(data, &a) && a.Text != ""
	case "remote_session_change":
		var a struct {
			claudeKind
			URL           json.RawMessage `json:"url"`
			Commit        string          `json:"commit"`
			PR            string          `json:"pr"`
			Send          bool            `json:"sendUserFileHint"`
			ManagedCommit bool            `json:"managedCommit"`
			ManagedPR     bool            `json:"managedPr"`
		}
		return claudeDecode(data, &a) && string(a.URL) == "null" && !a.Send && !a.ManagedCommit && !a.ManagedPR
	case "auto_mode":
		var a struct {
			claudeKind
			Consent   bool   `json:"autoModeConsentFlow"`
			Finish    bool   `json:"finishExposedWork"`
			Wording   bool   `json:"approvalWording"`
			Own       bool   `json:"stopOwnProgramsOnly"`
			Bash      bool   `json:"bashFirst"`
			Steer     bool   `json:"steerOnly"`
			BashSteer string `json:"bashFirstSteer"`
			Bypass    *bool  `json:"bypass"`
		}
		return l.permission == "auto" && claudeDecode(data, &a) && a.Bypass != nil && !*a.Bypass && !a.Consent && !a.Finish && a.Own &&
			(!a.Bash && a.BashSteer == "" || a.Bash && a.BashSteer == "relaxed")
	case "deferred_tools_delta":
		var a struct {
			claudeKind
			Names   []string `json:"addedNames"`
			Lines   []string `json:"addedLines"`
			Removed []string `json:"removedNames"`
			Hidden  []string `json:"wireHiddenNames"`
			Readded []string `json:"readdedNames"`
			Pending []string `json:"pendingMcpServers"`
			Auth    []string `json:"needsAuthMcpServers"`
			Failed  []string `json:"failedMcpServers"`
		}
		if !claudeDecode(data, &a) || len(a.Names) == 0 || len(a.Names) != len(a.Lines) ||
			len(a.Removed)+len(a.Hidden)+len(a.Readded)+len(a.Pending)+len(a.Auth)+len(a.Failed) != 0 {
			return false
		}
		for i, name := range a.Names {
			if name != a.Lines[i] && !(name == "McpTaskCheck" && strings.HasPrefix(a.Lines[i], "McpTaskCheck: ")) {
				return false
			}
			switch name {
			case "CronCreate", "CronDelete", "CronList", "EnterPlanMode", "EnterWorktree", "ExitPlanMode", "ExitWorktree",
				"McpTaskCheck", "Monitor", "NotebookEdit", "SendMessage", "TaskCreate", "TaskGet",
				"TaskList", "TaskStop", "TaskUpdate", "WebFetch", "WebSearch":
			default:
				return false
			}
		}
		return true
	case "agent_listing_delta":
		var a struct {
			claudeKind
			Names   []string `json:"addedTypes"`
			Lines   []string `json:"addedLines"`
			Builtin []string `json:"builtInTypes"`
			Plugins []string `json:"builtInPluginTypes"`
			Removed []string `json:"removedTypes"`
			Initial bool     `json:"isInitial"`
			Note    bool     `json:"showConcurrencyNote"`
		}
		if !claudeDecode(data, &a) || !a.Initial || len(a.Plugins)+len(a.Removed) != 0 || len(a.Names) == 0 ||
			len(a.Names) != len(a.Lines) || !slices.Equal(a.Names, a.Builtin) {
			return false
		}
		for _, name := range a.Names {
			switch name {
			case "claude", "claude-code-guide", "Explore", "general-purpose", "Plan", "statusline-setup":
			default:
				return false
			}
		}
		return true
	case "skill_listing":
		var a struct {
			claudeKind
			Content string   `json:"content"`
			Count   int      `json:"skillCount"`
			Initial bool     `json:"isInitial"`
			Names   []string `json:"names"`
			Digests []string `json:"digests"`
		}
		if !claudeDecode(data, &a) || !a.Initial || a.Content == "" || a.Count == 0 || a.Count != len(a.Names) || a.Count != len(a.Digests) {
			return false
		}
		for i, name := range a.Names {
			switch name {
			case "dataviz", "update-config", "keybindings-help", "code-review", "simplify", "fewer-permission-prompts",
				"loop", "claude-api", "workflow-authoring", "run", "plugin-authoring", "init", "security-review":
			default:
				return false
			}
			if len(a.Digests[i]) != 16 {
				return false
			}
			if _, err := hex.DecodeString(a.Digests[i]); err != nil {
				return false
			}
		}
		return true
	case "prompt_snapshot":
		var a struct {
			claudeKind
			System    []string `json:"systemPrompt"`
			Prefix    string   `json:"cliPrefix"`
			Reminder  bool     `json:"reminderFold"`
			Echo      bool     `json:"echoWireToolInputs"`
			Rendering string   `json:"contextRendering"`
			Turns     bool     `json:"systemTurns"`
			Header    bool     `json:"toolChangeHeader"`
			Inline    bool     `json:"inlineTools"`
			Kept      bool     `json:"keptReminders"`
			Tools     []struct {
				Name        string     `json:"name"`
				Description string     `json:"description"`
				Schema      claudeTool `json:"schema"`
			} `json:"tools"`
		}
		if !claudeDecode(data, &a) || len(a.System) == 0 || a.Rendering != "announced" || a.Echo || a.Inline || a.Kept || a.Reminder {
			return false
		}
		if len(a.Tools) != len(l.tools) {
			return false
		}
		for _, t := range a.Tools {
			if t.Name == "" || t.Name != t.Schema.Name || t.Description != t.Schema.Description || !reflect.DeepEqual(l.tools[t.Name], t.Schema) {
				return false
			}
			delete(l.tools, t.Name)
		}
		return true
	}
	return false
}
