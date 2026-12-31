export function agentGuidesEnabled() {
  return process.env.NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES === '1'
}

export const settingsPrompt = `Follow https://cloudfield.ai/agent-settings.md to copy my settings. Never copy credentials.
Stop and tell me if you can’t read it all. Wait for my approval before uploading.`
