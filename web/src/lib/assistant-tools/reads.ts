import type { ToolRow } from './row'

export const reads: Record<string, ToolRow> = {
  cloudfield_session_files: { read: ['session file', 'session files'] },
  cloudfield_session_evidence: { read: ['evidence packet', 'evidence packets'] },
  cloudfield_session_screens: { read: ['session screen', 'session screens'] },
  cloudfield_server_state: { read: (input) => (input.action === 'log' ? ['server log', 'server logs'] : ['server status', 'server statuses']) },
  cloudfield_pull_request: { read: ['pull request', 'pull requests'] },
  cloudfield_team_state: { read: ['team state read', 'team state reads'] },
  cloudfield_my_settings: { read: ['setting', 'settings'] },
  cloudfield_linear: { read: ['Linear record', 'Linear records'] },
  cloudfield_read_request: { read: ['pending request', 'pending requests'] },
  cloudfield_view_capture: { read: ['session capture', 'session captures'] },
}
