import { useRef, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { CodeBlock } from '@/components/ui/code'
import { agentGuidesEnabled, settingsPrompt } from '@/lib/agent-guides'
import { configPrompt } from '@/lib/config-prompt'
import { cn, focusRing } from '@/lib/utils'
import { useStore } from '@/store'

const guides = 'https://github.com/cloudfield-ai/cloudfield/blob/main/docs'

function Guide({ to, children }: { to: string; children: ReactNode }) {
  return (
    <a href={`${guides}/${to}`} target="_blank" rel="noreferrer" className="text-accent underline-offset-2 hover:underline">
      {children}
    </a>
  )
}

export function ConfigPrompt() {
  const navigate = useStore((state) => state.navigate)
  const text = agentGuidesEnabled() ? settingsPrompt : configPrompt
  const prompt = useRef<HTMLPreElement>(null)
  return (
    <section aria-label="Agent config files" className="flex min-w-0 flex-col gap-2 text-ui text-text">
      <p>
        Paste this prompt into Claude Code, Codex, opencode, or another agent on the computer that has your
        configuration; it picks what to upload, asks you first, and uploads with the{' '}
        <code className="font-code">cloudfield</code> CLI.
      </p>
      <p>
        That computer needs the <code className="font-code">cloudfield</code> CLI,{' '}
        <Guide to="client-install.md#the-install-script">installed</Guide> and{' '}
        <Guide to="agents.md#add-another-laptop">linked to this server</Guide> with{' '}
        <code className="font-code">cloudfield link</code>.
      </p>
      <CodeBlock
        ref={prompt}
        tabIndex={0}
        aria-label="Prompt"
        className={cn(focusRing, 'max-h-72 overflow-y-auto whitespace-pre-wrap break-words')}
      >
        {text}
      </CodeBlock>
      <div className="flex flex-wrap gap-2">
        <CopyButton text={text} source={prompt} variant="secondary" size="sm">Copy prompt</CopyButton>
        <Button size="sm" variant="secondary" onClick={() => navigate('files', { home: 'open' })}>
          Open remote files
        </Button>
      </div>
    </section>
  )
}
