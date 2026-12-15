import type { ToolRow } from './row'

export const reads: Record<string, ToolRow> = {
  aether_session_files: { read: ['session file', 'session files'] },
  aether_session_evidence: { read: ['evidence packet', 'evidence packets'] },
  aether_session_screens: { read: ['session screen', 'session screens'] },
  aether_server_state: { read: (input) => (input.action === 'log' ? ['server log', 'server logs'] : ['server status', 'server statuses']) },
  aether_pull_request: { read: ['pull request', 'pull requests'] },
  aether_team_state: { read: ['team state read', 'team state reads'] },
  aether_my_settings: { read: ['setting', 'settings'] },
  aether_linear: { read: ['Linear record', 'Linear records'] },
  aether_read_request: { read: ['pending request', 'pending requests'] },
  aether_view_capture: { read: ['session capture', 'session captures'] },
}
