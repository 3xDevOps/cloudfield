package native

import (
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// Paginated rollouts carry the conversation twice, as retained messages and
// completed items. A complete text turn must agree in both representations.
type codexPage struct {
	ordinal, sequence            uint64
	turns                        map[string]bool
	root, prompt, reply, replyID string
	asked, answered              bool
}

func codexPageField(name string) bool {
	return name == "includeInstructions" || name != "includeinstructions" && codexField(name)
}

type codexAttribution struct {
	Turn    string  `json:"turn_id"`
	Root    string  `json:"root_turn_id"`
	Trigger string  `json:"turn_trigger"`
	Parent  *string `json:"parent_turn_id"`
	Path    *string `json:"initiating_agent_path"`
}

func (p *codexPage) start(turn, root string, a *codexAttribution) bool {
	if p.turns[turn] || a == nil || a.Turn != turn || root == "" || a.Root != root || a.Parent != nil || a.Path != nil {
		return false
	}
	if p.turns == nil {
		p.turns = make(map[string]bool)
	}
	p.turns[turn] = true
	p.root, p.prompt, p.reply, p.replyID = root, "", "", ""
	p.asked, p.answered = false, false
	return true
}

func (p *codexPage) validReceipt(r *codexReadReceipt) bool {
	if r == nil {
		return true
	}
	profile, _ := harness.Lookup("codex")
	return len(p.turns) > 0 && profile.ConversationID.MatchString(r.Revision) &&
		(r.First == nil || *r.First == "" || p.turns[*r.First]) && (r.Last == nil || p.turns[*r.Last])
}

type codexMessageMetadata struct {
	Sequence uint64  `json:"history_sequence"`
	Sampled  uint64  `json:"sampled_through_sequence"`
	Client   bool    `json:"client_authored"`
	Order    *uint64 `json:"user_input_order"`
	Source   *struct {
		ID struct {
			Message string `json:"message_id"`
			Turn    string `json:"turn_id"`
			Role    string
		}
		Revision string
		Complete bool
	} `json:"retained_source"`
}

func (p *codexPage) message(raw json.RawMessage, meta *codexMessageMetadata, turn string) bool {
	var item struct {
		Type, Role, ID, Status, Phase string
		Content                       []struct {
			Type, Text  string
			Annotations []json.RawMessage
		}
		Details struct {
			Turn     string   `json:"turn_id"`
			Time     float64  `json:"create_time"`
			Kinds    []string `json:"content_item_kinds"`
			Metadata []struct {
				Provenance struct {
					Type string
					Hook bool
				}
			} `json:"content_item_metadata"`
		} `json:"internal_chat_message_metadata_passthrough"`
	}
	if !decode(raw, &item) || item.Type != "message" || item.ID == "" || meta == nil || meta.Sequence != p.sequence+1 ||
		meta.Sampled > p.sequence || item.Details.Turn != turn || len(item.Content) == 0 || len(item.Content) != len(item.Details.Kinds) {
		return false
	}
	p.sequence++
	for _, block := range item.Content {
		if block.Text == "" || len(block.Annotations) != 0 || block.Type != "input_text" && block.Type != "output_text" {
			return false
		}
	}
	for _, info := range item.Details.Metadata {
		if info.Provenance.Hook {
			return false
		}
	}
	if meta.Source == nil {
		return (item.Role == "user" || item.Role == "developer") && meta.Order == nil && p.prompt == ""
	}
	s := meta.Source
	if !s.Complete || s.ID.Message != item.ID || s.ID.Turn != turn || s.ID.Role != item.Role || len(item.Content) != 1 {
		return false
	}
	block := item.Content[0]
	switch item.Role {
	case "user":
		if block.Type != "input_text" || p.prompt != "" {
			return false
		}
		p.prompt = block.Text
	case "assistant":
		if block.Type != "output_text" || p.answered || item.Status != "completed" || p.replyID != item.ID || p.reply != block.Text {
			return false
		}
		p.answered = true
	default:
		return false
	}
	return true
}

func (p *codexPage) completed(raw json.RawMessage, thread, turn string) bool {
	var e struct {
		Type      string
		Thread    string `json:"thread_id"`
		Turn      string `json:"turn_id"`
		Started   int64  `json:"started_at_ms"`
		Completed int64  `json:"completed_at_ms"`
		Item      struct {
			Type, ID string
			Client   string `json:"client_id"`
			Content  []struct {
				Type, Text string
				Elements   []json.RawMessage `json:"text_elements"`
			}
		}
	}
	if !decode(raw, &e) || e.Thread != thread || e.Turn != turn || e.Item.ID == "" || len(e.Item.Content) != 1 {
		return false
	}
	block := e.Item.Content[0]
	if block.Text == "" || len(block.Elements) != 0 {
		return false
	}
	switch e.Item.Type {
	case "UserMessage":
		if p.asked || block.Type != "text" || p.prompt != block.Text {
			return false
		}
		p.asked = true
	case "AgentMessage":
		if !p.asked || p.reply != "" || block.Type != "Text" {
			return false
		}
		p.replyID, p.reply = e.Item.ID, block.Text
	default:
		return false
	}
	return true
}

func validCodexUsage(raw json.RawMessage, thread, session, turn, root string) bool {
	type counts struct {
		Input     int64 `json:"input_tokens"`
		Cache     int64 `json:"cached_input_tokens"`
		Write     int64 `json:"cache_write_input_tokens"`
		Output    int64 `json:"output_tokens"`
		Reasoning int64 `json:"reasoning_output_tokens"`
		Total     int64 `json:"total_tokens"`
	}
	var r struct {
		Thread      string `json:"thread_id"`
		Session     string `json:"session_id"`
		Turn        string `json:"turn_id"`
		Root        string `json:"root_turn_id"`
		Response    string `json:"response_id"`
		Usage       counts
		TurnUsage   counts `json:"turn_token_usage"`
		ThreadUsage counts `json:"thread_token_usage"`
	}
	return decode(raw, &r) && r.Thread == thread && r.Session == session && r.Turn == turn && r.Root == root
}

type codexPreferences struct {
	Model, Cwd    string
	Approval      json.RawMessage     `json:"approval_policy"`
	Reviewer      string              `json:"approvals_reviewer"`
	Permission    json.RawMessage     `json:"permission_profile"`
	Active        struct{ ID string } `json:"active_permission_profile"`
	Collaboration json.RawMessage     `json:"collaboration_mode"`
	Disabled      []string            `json:"disabled_plugin_ids"`
}

func validCodexContext(raw json.RawMessage, turn, root, cwd string) bool {
	var c struct {
		codexPreferences
		Turn            string          `json:"turn_id"`
		Root            string          `json:"root_turn_id"`
		Version         string          `json:"multi_agent_version"`
		Realtime        bool            `json:"realtime_active"`
		Sandbox         json.RawMessage `json:"sandbox_policy"`
		Filesystem      json.RawMessage `json:"file_system_sandbox_policy"`
		Effort, Summary string
	}
	return decode(raw, &c) && c.Cwd == cwd && c.Model != "" && c.Turn == turn && c.Root == root && !c.Realtime
}

func validCodexSettings(raw json.RawMessage, thread, cwd string) bool {
	var s struct {
		Type     string
		Thread   string `json:"thread_id"`
		Settings struct {
			codexPreferences
			Provider          string   `json:"model_provider_id"`
			Tier              string   `json:"service_tier"`
			Effort            string   `json:"reasoning_effort"`
			Summary           string   `json:"reasoning_summary"`
			RequestedReviewer string   `json:"requested_approvals_reviewer"`
			Roots             []string `json:"runtime_workspace_roots"`
		} `json:"thread_settings"`
	}
	if !decode(raw, &s) || s.Thread != thread || s.Settings.Cwd != cwd || len(s.Settings.Roots) != 1 || s.Settings.Roots[0] != cwd {
		return false
	}
	return s.Settings.Tier == "" && s.Settings.Effort == "" && s.Settings.Summary == "" ||
		s.Settings.Tier == "default" && (s.Settings.Effort == "" || s.Settings.Effort == "medium") &&
			(s.Settings.Summary == "none" || s.Settings.Summary == "auto")
}

func validCodexWorld(raw json.RawMessage, cwd string) bool {
	var world struct {
		Full  *bool
		State *struct {
			Agents        struct{}                                   `json:"agents_md"`
			Apps          bool                                       `json:"apps_instructions"`
			Collaboration struct{ Mode, Model, Instructions string } `json:"collaboration_mode"`
			Guidance      string                                     `json:"context_window_guidance"`
			Environments  *struct {
				Environments struct {
					Local struct{ Cwd, Status, Shell string }
				}
				Date                 string `json:"current_date"`
				Timezone, Filesystem string
			}
			Instructions bool `json:"environments_instructions"`
			Attribution  bool `json:"git_attribution"`
			HostSkills   struct {
				Body    string
				Include bool `json:"includeInstructions"`
			} `json:"host_skills"`
			Developer   struct{} `json:"managed_developer_instructions"`
			Model       string
			Catalog     string   `json:"model_catalog"`
			Multi       struct{} `json:"multi_agent_mode"`
			Permissions struct {
				Instructions string
				Approved     []json.RawMessage `json:"approved_command_prefixes"`
			}
			Persistent struct{} `json:"persistent_mode"`
			Plugins    bool     `json:"plugins_instructions"`
			Realtime   struct{ Active bool }
			Skills     struct {
				Include bool `json:"includeInstructions"`
			}
		}
	}
	if !decode(raw, &world) || world.Full == nil || world.State == nil {
		return false
	}
	s := world.State
	return !s.Realtime.Active && len(s.Permissions.Approved) == 0 && (s.Environments == nil || s.Environments.Environments.Local.Cwd == cwd)
}
