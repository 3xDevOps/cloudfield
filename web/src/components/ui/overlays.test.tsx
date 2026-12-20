import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { DropdownMenu as MenuPrimitive } from 'radix-ui'
import { toast } from 'sonner'
import { Confirm } from '@/components/confirm'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import {
  Menu,
  MenuCheckboxItem,
  MenuContent,
  MenuItem,
  MenuLabel,
  MenuSeparator,
  MenuTrigger,
} from '@/components/ui/menu'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Toaster } from '@/components/ui/toast'
import { atViewport } from '@/test/viewport'

function ItemsMenu({ count }: { count: number }) {
  return (
    <Menu>
      <MenuTrigger asChild>
        <Button>Actions</Button>
      </MenuTrigger>
      <MenuContent>
        <MenuLabel>Run</MenuLabel>
        {Array.from({ length: count }, (_, i) => (
          <MenuItem key={i}>Item {i + 1}</MenuItem>
        ))}
        <MenuSeparator />
        <MenuCheckboxItem checked>Show archived</MenuCheckboxItem>
      </MenuContent>
    </Menu>
  )
}

async function openMenu() {
  screen.getByRole('button', { name: 'Actions' }).focus()
  await userEvent.keyboard('{Enter}')
  return screen.findByRole('menu')
}

test('a menu opens from the keyboard and arrows walk its items', async () => {
  render(<ItemsMenu count={2} />)
  const menu = await openMenu()
  const items = within(menu).getAllByRole('menuitem')
  await waitFor(() => expect(document.activeElement).toBe(items[0]))
  await userEvent.keyboard('{ArrowDown}')
  expect(document.activeElement).toBe(items[1])
  expect(items[1].className).toContain('forced-colors:data-[highlighted]:outline-solid')
  expect(within(menu).getByRole('separator')).toBeDefined()
  expect(within(menu).getByRole('menuitemcheckbox', { name: 'Show archived' }).getAttribute('aria-checked')).toBe('true')
  await userEvent.keyboard('{Escape}')
  expect(screen.queryByRole('menu')).toBeNull()
})

test('a long menu on a phone opens as a bottom sheet', async () => {
  atViewport(390, { pointer: 'coarse' })
  render(<ItemsMenu count={6} />)
  const menu = await openMenu()
  expect(menu.hasAttribute('data-sheet')).toBe(true)
  expect(menu.className).toContain('animate-sheet-up')
})

function GroupedItems() {
  return (
    <MenuPrimitive.Group aria-label="Sessions">
      {Array.from({ length: 7 }, (_, i) => (
        <MenuItem key={i}>Run {i + 1}</MenuItem>
      ))}
    </MenuPrimitive.Group>
  )
}

test('items inside a group or a caller\'s component count toward the sheet', async () => {
  atViewport(390, { pointer: 'coarse' })
  render(
    <Menu>
      <MenuTrigger asChild>
        <Button>Actions</Button>
      </MenuTrigger>
      <MenuContent>
        <GroupedItems />
      </MenuContent>
    </Menu>,
  )
  const menu = await openMenu()
  expect(menu.hasAttribute('data-sheet')).toBe(true)
})

test('a short menu on a phone stays a popup', async () => {
  atViewport(390, { pointer: 'coarse' })
  render(<ItemsMenu count={5} />)
  const menu = await openMenu()
  expect(menu.hasAttribute('data-sheet')).toBe(false)
})

test('a long menu on a wide screen stays a popup', async () => {
  atViewport(1280)
  render(<ItemsMenu count={10} />)
  const menu = await openMenu()
  expect(menu.hasAttribute('data-sheet')).toBe(false)
  expect(menu.className).toContain('animate-overlay-in')
  expect(menu.className).toContain('motion-reduce:animate-none')
  // Forced colours drop the shadow; the outline that replaces it must beat Radix's inline `outline: none`.
  expect(menu.style.outlineStyle).toBe('none')
  expect(menu.className).toContain('forced-colors:outline-solid!')
})

function OpenDialog({ variant }: { variant?: 'center' | 'side' | 'bottom' }) {
  return (
    <Dialog open>
      <DialogContent variant={variant}>
        <DialogTitle>Rename session</DialogTitle>
        <DialogDescription>Give the run a name.</DialogDescription>
      </DialogContent>
    </Dialog>
  )
}

test('a dialog is named by its title and closes from its Close button', async () => {
  const onOpenChange = vi.fn()
  render(
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>Rename session</DialogTitle>
        <DialogDescription>Give the run a name.</DialogDescription>
      </DialogContent>
    </Dialog>,
  )
  const dialog = screen.getByRole('dialog', { name: 'Rename session' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
  expect(onOpenChange).toHaveBeenCalledWith(false)
})

test('a dialog that opens on its own shows no hint on the control it focuses', async () => {
  fireEvent.keyDown(document.body, { key: 'Tab' })
  await act(() => new Promise((resolve) => setTimeout(() => setTimeout(resolve))))
  render(
    <Dialog defaultOpen>
      <DialogContent>
        <DialogTitle>Takeover request</DialogTitle>
        <DialogDescription>Someone wants the terminal.</DialogDescription>
      </DialogContent>
    </Dialog>,
  )
  await waitFor(() => expect(screen.getByRole('dialog').contains(document.activeElement)).toBe(true))
  expect(screen.queryByRole('tooltip')).toBeNull()
})

test('one Escape closes a hint and the dialog under it', async () => {
  render(
    <Dialog defaultOpen>
      <DialogContent>
        <DialogTitle>Rename session</DialogTitle>
        <DialogDescription>Give the run a name.</DialogDescription>
        <input aria-label="Name" />
      </DialogContent>
    </Dialog>,
  )
  const dialog = screen.getByRole('dialog', { name: 'Rename session' })
  within(dialog).getByRole('textbox').focus()
  await userEvent.tab()
  expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Close' }))
  await screen.findByRole('tooltip')
  await userEvent.keyboard('{Escape}')
  expect(screen.queryByRole('tooltip')).toBeNull()
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a centred dialog becomes a bottom sheet below md, and stills under reduced motion', () => {
  render(<OpenDialog />)
  const dialog = screen.getByRole('dialog')
  expect(dialog.getAttribute('data-variant')).toBe('center')
  for (const token of ['animate-dialog-in', 'shadow-dialog', 'max-md:bottom-[var(--keyboard-inset,0px)]', 'max-md:animate-sheet-up', 'motion-reduce:animate-none']) {
    expect(dialog.className).toContain(token)
  }
})

test.each([
  ['side', 'animate-sheet-right'],
  ['bottom', 'animate-sheet-up'],
] as const)('a %s dialog slides in from its edge', (variant, animation) => {
  render(<OpenDialog variant={variant} />)
  const dialog = screen.getByRole('dialog')
  expect(dialog.getAttribute('data-variant')).toBe(variant)
  expect(dialog.className).toContain(animation)
})

test('an alert dialog focuses Cancel; its action is ink unless it loses something', async () => {
  render(
    <AlertDialog open>
      <AlertDialogContent>
        <AlertDialogTitle>Kill session</AlertDialogTitle>
        <AlertDialogDescription>The agent stops at once.</AlertDialogDescription>
        <AlertDialogCancel>Cancel</AlertDialogCancel>
        <AlertDialogAction>Keep going</AlertDialogAction>
        <AlertDialogAction variant="danger">Kill session</AlertDialogAction>
      </AlertDialogContent>
    </AlertDialog>,
  )
  const dialog = screen.getByRole('alertdialog', { name: 'Kill session' })
  await waitFor(() => expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Cancel' })))
  expect(within(dialog).getByRole('button', { name: 'Keep going' }).className).toContain('bg-action')
  expect(within(dialog).getByRole('button', { name: 'Kill session' }).className).toContain('bg-state-failed-soft')
  expect(dialog.className).toContain('max-w-100')
})

test('an alert says Esc keeps it until its action is under way, and widens for a second choice', async () => {
  let finish!: () => void
  const { unmount } = render(
    <Confirm title="Delete workspace?" description="Its sessions go too." action="Delete" onConfirm={() => new Promise<void>((resolve) => { finish = resolve })} onClose={() => {}} />,
  )
  const dialog = screen.getByRole('alertdialog', { name: 'Delete workspace?' })
  expect(dialog.className).toContain('max-w-100')
  expect(dialog.textContent).toContain('keeps it')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(dialog.textContent).not.toContain('keeps it'))
  await act(async () => finish())
  unmount()
  render(
    <Confirm title="Remove Alice?" description="She holds sessions." action="Remove" secondary={<Button variant="secondary">Show Alice's sessions</Button>} onConfirm={async () => {}} onClose={() => {}} />,
  )
  expect(screen.getByRole('alertdialog', { name: 'Remove Alice?' }).className).toContain('max-w-120')
})

test.each([
  [undefined, 'max-w-120'],
  ['sm', 'max-w-100'],
  ['lg', 'max-w-160'],
] as const)('a %s dialog takes its width from the three sizes', (size, width) => {
  render(
    <Dialog open>
      <DialogContent size={size}>
        <DialogTitle>Rename session</DialogTitle>
        <DialogDescription>Give the run a name.</DialogDescription>
      </DialogContent>
    </Dialog>,
  )
  expect(screen.getByRole('dialog').className).toContain(width)
})

test('a popover opens on its trigger and closes on Escape', async () => {
  render(
    <Popover>
      <PopoverTrigger asChild>
        <Button>Details</Button>
      </PopoverTrigger>
      <PopoverContent aria-label="Session details">Branch main</PopoverContent>
    </Popover>,
  )
  await userEvent.click(screen.getByRole('button', { name: 'Details' }))
  const popover = await screen.findByRole('dialog', { name: 'Session details' })
  expect(popover.className).toContain('shadow-overlay')
  await userEvent.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a toast wears the floating surface, and a failed one its tone, with a Dismiss button', async () => {
  render(<Toaster />)
  act(() => {
    toast('Branch pulled')
    toast.error('Pause failed: the server did not answer', { action: { label: 'Retry', onClick: () => {} } })
  })
  const card = (await screen.findByText('Branch pulled')).closest('[data-sonner-toast]')!
  expect(card.className).toContain('bg-raised')
  expect(card.className).toContain('shadow-overlay')
  const failed = (await screen.findByText('Pause failed: the server did not answer')).closest('[data-sonner-toast]')!
  expect(failed.getAttribute('data-type')).toBe('error')
  expect(failed.className).toContain('data-[type=error]:shadow-overlay-failed!')
  expect(within(failed as HTMLElement).getByRole('button', { name: 'Dismiss' })).toBeDefined()
  // Drawn at 22px, it takes a finger's 44px on a touch screen, under an action it reaches past.
  expect(within(failed as HTMLElement).getByRole('button', { name: 'Dismiss' }).className).toContain('coarse:after:-inset-2.75')
  expect(within(failed as HTMLElement).getByRole('button', { name: 'Retry' }).className.split(' ')).toContain('relative')
  // Sonner moves a toast under the finger with its own transition off; the entrance's must not take over.
  expect(card.className).toContain('data-[swiping=true]:transition-none!')
})

test('a callout names its tone with an icon tile, which a folded row leaves out', () => {
  render(
    <>
      <Callout tone="warning" title="Near the limit">Uses 82% of its disk.</Callout>
      <Callout tone="paused" icon={false}>Starting sandbox</Callout>
    </>,
  )
  const warning = screen.getByText('Near the limit').closest('[data-slot="callout"]')!
  expect(warning.getAttribute('data-tone')).toBe('warning')
  expect(warning.querySelector('[data-slot="icon-tile"]')!.className).toContain('text-state-warning')
  expect(screen.getByText('Starting sandbox').closest('[data-slot="callout"]')!.querySelector('[data-slot="icon-tile"]')).toBeNull()
})

test('a callout\'s detail follows its sentence in one flow, so it wraps under the sentence', () => {
  render(<Callout tone="failed" title="Push refused">The remote rejected the branch.</Callout>)
  const title = screen.getByText('Push refused')
  const detail = screen.getByText('The remote rejected the branch.')
  expect([title.tagName, detail.tagName]).toEqual(['SPAN', 'SPAN'])
  expect(title.parentElement).toBe(detail.parentElement)
})
