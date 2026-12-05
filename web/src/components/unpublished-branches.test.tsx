import { render, screen } from '@testing-library/react'
import { UnpublishedBranches } from '@/components/unpublished-branches'
import type { PublishRefusal } from '@/lib/types'

const refused: PublishRefusal = {
  branch: 'cloudfield/run-export-1', outcome: 'refused', head: '5f3e2a1c9b', size: 612368384, whole: true, bound: 536870912,
  command: 'sudo git -C /var/lib/aether/repos/ws-example.git config receive.maxInputSize 612368384', note: 'server words',
}

const said = () => screen.getByRole('status').textContent?.replace(/\s+/g, ' ') ?? ''

describe('UnpublishedBranches', () => {
  it('says a refusal in readable sizes, with the command on its own line to copy', () => {
    render(<UnpublishedBranches refusals={[refused]} />)
    expect(said()).toContain('Branch not published')
    expect(said()).toContain('its new commits are 584 MiB (612368384 bytes), over this workspace\'s 512 MiB bound.')
    expect(said()).toContain('To publish them, an operator raises the bound on the server, setting it to at least 612368384 bytes:')
    expect(said()).toContain('The commits are kept; the server publishes them within the hour after that, or when it next starts.')
    expect(screen.getByRole('status').querySelector('pre')?.textContent).toBe(refused.command)
    expect(screen.getByRole('button', { name: 'Copy command' })).toBeDefined()
    expect(screen.getByText('cloudfield/run-export-1').tagName).toBe('CODE')
  })

  it('says a size cut short is a lower bound', () => {
    render(<UnpublishedBranches refusals={[{ ...refused, whole: false, size: 20000, bound: 10240, command: 'sudo git -C /r config receive.maxInputSize <bytes>' }]} />)
    expect(said()).toContain('its new commits are at least 19.5 KiB (20000 bytes), over this workspace\'s 10 KiB bound.')
    expect(said()).toContain('setting it above 20000 bytes:')
  })

  it('says a member deleted the branch, with no command', () => {
    render(<UnpublishedBranches refusals={[{ ...refused, outcome: 'branch-deleted', command: undefined }]} />)
    expect(said()).toContain('a member deleted it, and no ref of the workspace holds the session\'s HEAD 5f3e2a1c9b.')
    expect(screen.queryByRole('button', { name: 'Copy command' })).toBeNull()
  })

  it('shows nothing without a refusal', () => {
    const { container } = render(<UnpublishedBranches refusals={[]} />)
    expect(container.innerHTML).toBe('')
  })
})
