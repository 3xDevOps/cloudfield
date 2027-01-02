import { agentLabel } from '@/components/launch/modes'
import type { AgentInfo, LaunchMode } from '@/lib/types'

const adapters: Record<string, string> = {
  claude: 'an adapter published by Anthropic, Zed and JetBrains',
  codex: 'an adapter from the ACP registry',
  pi: 'an experimental community adapter',
}

type Login = { command: string; hint: string; alternative?: string }

const logins: Record<string, Login> = {
  claude: { command: 'claude', hint: 'Start Claude Code, then type /login.', alternative: 'For a separate API key, use ANTHROPIC_API_KEY.' },
  codex: {
    command: 'codex login --device-auth',
    hint: 'Open the printed URL and enter the code. Device code login must be on in ChatGPT’s security settings, or in your ChatGPT workspace’s permissions.',
  },
  pi: { command: 'pi', hint: 'Use /login in pi to choose a provider.', alternative: 'Use ANTHROPIC_API_KEY or OPENAI_API_KEY.' },
  omp: { command: 'omp', hint: 'Use /login in omp to choose a provider.', alternative: 'Use ANTHROPIC_API_KEY or OPENAI_API_KEY.' },
  opencode: { command: 'opencode auth login', hint: 'Pick your provider.', alternative: 'Use ANTHROPIC_API_KEY or OPENAI_API_KEY.' },
  copilot: {
    command: 'copilot login --device-code',
    hint: 'Open the printed URL and enter the code. The Environment has no keychain, so answer y to store the token in ~/.copilot/config.json.',
    alternative: 'Use COPILOT_GITHUB_TOKEN with a fine-grained token that has Copilot Requests permission.',
  },
  gemini: {
    command: 'NO_BROWSER=true gemini',
    hint: 'For Code Assist Standard or Enterprise, choose Sign in with Google and set GOOGLE_CLOUD_PROJECT in ~/.gemini/.env.',
    alternative: 'Use GEMINI_API_KEY with a paid Gemini key.',
  },
  antigravity: {
    command: 'agy',
    hint: 'Choose Google OAuth or a Google Cloud project in agy and follow the browser prompt.',
    alternative: 'Use GEMINI_API_KEY and set "modelProvider":"gemini" in ~/.gemini/antigravity-cli/settings.json.',
  },
  cursor: { command: 'NO_OPEN_BROWSER=1 agent login', hint: 'Open the printed URL in your browser.', alternative: 'Use CURSOR_API_KEY.' },
}

const switchToAsk = 'Runs with full permissions by default, like Standard; switch its mode in the session to be asked.'

const permissionNotes: Record<string, string> = {
  claude: switchToAsk,
  codex: switchToAsk,
  omp: 'Runs with full permissions; its ACP mode has no asking option.',
  pi: 'pi never asks for permission.',
  opencode: "Runs with full permissions through its config; a workspace's own permission rules still apply.",
  copilot: 'Runs with full permissions through --allow-all, which a session cannot take back.',
  gemini: switchToAsk,
  cursor: "Runs with full permissions through --force, unless your Cursor team's auto-run controls forbid it; switch to plan or ask in the session for read-only.",
}

export function label(agent: AgentInfo): string {
  return agentLabel(agent, agent.name)
}

export function enhancedSupported(agent: AgentInfo): boolean {
  return agent.enhanced === 'native' || agent.enhanced === 'adapter'
}

/** Whether setup recommends Enhanced for the agent, installed yet or not. */
export function suggestsEnhanced(agent: AgentInfo): boolean {
  return !!agent.enhanced_default && enhancedSupported(agent)
}

export function enhancedUnavailable(agent: AgentInfo): string | null {
  if (enhancedSupported(agent)) return null
  return agent.source === 'member'
    ? `${label(agent)}: not available. Add an enhanced command to the agent to use it.`
    : `${label(agent)}: not available. The agent does not speak the Agent Client Protocol.`
}

export function defaultMode(agent: AgentInfo, remembered: LaunchMode | undefined): LaunchMode {
  if (remembered === 'acp' && !enhancedSupported(agent)) return 'tui'
  return remembered ?? (agent.default_mode === 'acp' ? 'acp' : 'tui')
}

export function setupMode(agent: AgentInfo, remembered: LaunchMode | undefined): 'tui' | 'acp' {
  if (!remembered && suggestsEnhanced(agent)) return 'acp'
  return defaultMode(agent, remembered) === 'acp' ? 'acp' : 'tui'
}

export function permissionNote(agent: AgentInfo, promptDefaults: boolean): string {
  if (promptDefaults && agent.source === 'shipped') {
    const native = agent.name === 'pi' ? 'Pi has no built-in permission prompts.' : 'The agent keeps its permission bypass.'
    return `${native} Ask me only affects tool requests sent to Cloudfield.`
  }
  return (agent.source === 'shipped' && permissionNotes[agent.name]) || "Permissions follow the agent's enhanced command."
}

export function supportWords(agent: AgentInfo): string {
  return enhancedSupported(agent) ? 'Standard / Enhanced' : 'Standard'
}

export function loginFor(agent: AgentInfo): Login | null {
  if (agent.source !== 'shipped') return null
  if (agent.name === 'claude' && agent.login_command) {
    return { ...logins.claude, hint: 'Follow the browser prompt to sign in with your Claude subscription.' }
  }
  return logins[agent.name] ?? null
}

/**
 * Whether a login that appears proves that the person signed in. omp fills the directory it keeps its login in when it starts.
 * pi writes an empty login file then, which a server without agent.install.output also takes for a login.
 */
export function provesSignIn(agent: AgentInfo, currentServer: boolean): boolean {
  if (agent.source !== 'shipped') return agent.login_found !== undefined
  return agent.name !== 'omp' && (agent.name !== 'pi' || currentServer)
}

/** Whether setup may end the agent's sign-in once its login shows. Gemini's setup hint has the person write a file that counts as one. */
export function loginEndsSignIn(agent: AgentInfo, currentServer: boolean): boolean {
  return provesSignIn(agent, currentServer) && !(agent.source === 'shipped' && agent.name === 'gemini')
}

/** Whether the sign-in dialog leads through the agent's sign-in, or says where else it happens; the others run their own in a terminal, on the setup screen. */
export function guidedSignIn(agent: AgentInfo): boolean {
  return (agent.source === 'shipped' && (agent.name === 'claude' || agent.name === 'codex')) || !!(agent.sign_in_refused || agent.sign_in_sandbox)
}

/** A login file that cannot sign the agent in is signed out; an agent's refusal alone may be a stale copy of a sound login. */
export function signedOutState(agent: AgentInfo): string {
  return agent.login_blocks_launch ? 'Signed out' : 'Sign-in refused'
}

export function signedOutTitle(agent: AgentInfo): string {
  return agent.login_blocks_launch ? `${label(agent)} is signed out` : `${label(agent)}'s sign-in was refused`
}

export function ready(agent: AgentInfo): boolean {
  return agent.installed === true && agent.login_found !== false && !agent.login_problem
}

export const enhancedAdvice = "Enhanced is needed for full functionality. In Standard, the agent's conversation stays in its terminal."

export const standardNoteTitle = 'Standard leaves out parts of Cloudfield'

/** What a Standard session of the agent lacks next to an Enhanced one. */
export function standardLosses(agent: AgentInfo): string[] {
  const losses = [
    'No agent messages, tool calls or diffs in Chat',
    'Permission prompts cannot be answered from Cloudfield',
    'No model, effort or session mode controls in a running session',
  ]
  if (agent.name === 'claude') losses.push('No cost in Insights or budgets')
  return losses
}

export function modeLines(agent: AgentInfo): { term: string; text: string }[] {
  if (!enhancedSupported(agent)) return []
  const name = label(agent)
  const lines = [
    {
      term: 'Support',
      text: agent.enhanced === 'native'
        ? `${name}: supported by the agent's own CLI`
        : `${name}: supported through ${adapters[agent.name] ?? 'an adapter'}`,
    },
    {
      term: 'Setup',
      text: agent.enhanced_installed
        ? 'Already installed'
        : agent.enhanced === 'native'
          ? 'Comes with the agent'
          : 'Installed with the agent in the next step',
    },
    { term: 'Switching', text: agent.switchable ? 'Switch a running agent from its header' : 'Chosen when the session starts' },
    {
      term: 'Fallback',
      text: `If ${agent.enhanced === 'native' ? 'Enhanced' : 'the adapter'} fails to start, the session tells you why and offers the terminal`,
    },
  ]
  if (agent.name === 'claude') {
    lines.push({ term: 'Billing', text: 'Uses your Claude login through the Claude Agent SDK; the session shows which account pays' })
  }
  return lines
}
