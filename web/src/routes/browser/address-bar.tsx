import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type { ReactNode, RefObject } from 'react'
import { flushSync } from 'react-dom'
import { Cable } from '@/components/icons'
import { Input } from '@/components/ui/input'
import { portAddress } from '@/lib/ports'
import type { DevPort } from '@/lib/types'
import { cn, surface } from '@/lib/utils'

/** Shows the page's address until someone types; what they type then stays
 * until it is submitted, dropped with Escape, or the page moves on while the
 * field is not focused. Pressed, typed in or stepped through with an arrow
 * key, it offers the run's listening ports that match; focus alone, which the
 * pane gives it as it opens, offers nothing. */
export function AddressBar({ url, going, disabled, ports, input, onSubmit, onOpened, place, trailing, loading, compact = false }: {
  /** The page's address. */
  url: string
  /** The address being opened, shown in its place until it is open or refused. */
  going: string
  disabled: boolean
  /** The listening ports to offer. */
  ports: DevPort[]
  input: RefObject<HTMLInputElement | null>
  /** Resolves true once the address was opened. */
  onSubmit: (address: string) => Promise<boolean>
  /** The address submitted here is open and nothing was typed since. */
  onOpened: () => void
  /** Where the page runs, at the leading end. */
  place?: ReactNode
  /** A control at the trailing end, inside the field. */
  trailing?: ReactNode
  /** A line sweeps along the field's foot while the page loads. */
  loading?: boolean
  /** The field is too narrow for the example address; Chromium drops the ellipsis of a focused field's placeholder. */
  compact?: boolean
}) {
  const [draft, setDraft] = useState<string | null>(null)
  const [offering, setOffering] = useState(false)
  const [chosen, setChosen] = useState<number | null>(null)
  const list = useId()
  const typing = useRef(draft)
  typing.current = draft
  const focused = useRef(false)
  const pressedIn = useRef(false)
  const shown = going || url
  const [resting, setResting] = useState(true)
  // At rest a narrow field keeps the host and port in view, which the scheme would push out of it.
  const atRest = compact && resting ? shown.replace(/^http:\/\//, '') : shown
  useEffect(() => {
    if (!focused.current) setDraft(null)
  }, [url])

  // The scheme comes back with focus, which has already selected what stood without it.
  useLayoutEffect(() => {
    if (compact && !resting) input.current?.select()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resting])

  const typed = (draft ?? '').trim().replace(/^https?:\/\//i, '')
  const offers = offering && !going ? ports.filter((port) => portAddress(port).includes(typed)) : []
  const active = offers.findIndex((port) => port.port === chosen)
  const submit = (address: string) => {
    setOffering(false)
    void onSubmit(address).then((opened) => {
      // An address typed since then stays, and keeps the keyboard.
      if (!opened || (typing.current !== null && typing.current !== address)) return
      setDraft(null)
      onOpened()
    })
  }
  const pick = (port: DevPort) => {
    setDraft(portAddress(port))
    submit(portAddress(port))
  }

  return (
    <form
      className="min-w-10 flex-1 @md:relative"
      onSubmit={(event) => {
        event.preventDefault()
        submit(draft ?? shown)
      }}
    >
      <div className="relative flex min-w-0 items-center">
      {place && <span className="pointer-events-none absolute left-2.5 z-[1] flex text-icon-faint [&_svg]:size-3.5">{place}</span>}
      <Input
        ref={input}
        role="combobox"
        aria-label="Address"
        aria-autocomplete="list"
        aria-expanded={offers.length > 0}
        aria-controls={offers.length > 0 ? list : undefined}
        aria-activedescendant={active >= 0 ? `${list}-${active}` : undefined}
        type="text"
        inputMode="url"
        enterKeyHint="go"
        autoCapitalize="off"
        autoCorrect="off"
        spellCheck={false}
        placeholder={compact ? 'Address' : 'localhost:3000'}
        value={draft ?? atRest}
        disabled={disabled}
        className={cn('h-7 rounded-full coarse:h-11', place && 'pl-8', trailing && 'pr-22')}
        onChange={(event) => {
          setDraft(event.target.value)
          setOffering(true)
          setChosen(null)
        }}
        onFocus={(event) => {
          focused.current = true
          setChosen(null)
          setResting(false)
          event.currentTarget.select()
        }}
        onBlur={() => {
          focused.current = false
          setResting(true)
          setOffering(false)
        }}
        // A press that focuses the field places a caret after onFocus has
        // selected the address, so the selection is made again on release.
        onMouseDown={(event) => {
          pressedIn.current = document.activeElement !== event.currentTarget
          setOffering(true)
        }}
        onMouseUp={(event) => {
          const field = event.currentTarget
          if (pressedIn.current && field.selectionStart === field.selectionEnd) field.select()
          pressedIn.current = false
        }}
        onKeyDown={(event) => {
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            if (!offering) setOffering(true)
            if (offers.length === 0) return
            event.preventDefault()
            const step = event.key === 'ArrowDown' ? 1 : -1
            setChosen(offers[active < 0 && step < 0 ? offers.length - 1 : (active + step + offers.length) % offers.length]!.port)
          } else if (event.key === 'Enter' && active >= 0) {
            event.preventDefault()
            pick(offers[active]!)
          } else if (event.key === 'Escape') {
            const field = event.currentTarget
            flushSync(() => {
              setDraft(null)
              setOffering(false)
            })
            field.select()
          }
        }}
      />
      {trailing && <span className="absolute right-0.75 flex items-center">{trailing}</span>}
      {loading && (
        <span aria-hidden className="pointer-events-none absolute inset-x-3 bottom-0 h-0.5 overflow-hidden rounded-full">
          <span className="block h-full w-1/3 animate-progress-sweep rounded-full bg-accent motion-reduce:animate-none" />
        </span>
      )}
      </div>
      {offers.length > 0 && (
        <ul id={list} role="listbox" aria-label="Listening ports" className={cn(surface, 'absolute inset-x-2 top-full z-30 mt-1 max-h-56 animate-overlay-in overflow-y-auto p-1 motion-reduce:animate-none @md:inset-x-0 @md:max-w-md')}>
          {offers.map((port, index) => (
            <li
              key={port.port}
              id={`${list}-${index}`}
              role="option"
              aria-selected={index === active}
              // The press must not take focus from the field it fills.
              onMouseDown={(event) => {
                event.preventDefault()
                pick(port)
              }}
              className={cn('flex h-8 min-w-0 cursor-pointer items-center gap-2 rounded-control px-1.5 text-ui-sm text-text hover:bg-hover coarse:h-11', index === active && 'bg-hover')}
            >
              <Cable aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
              <span className="shrink-0 font-code">{portAddress(port)}</span>
              {port.process && <span className="min-w-0 truncate text-muted">{port.process}</span>}
            </li>
          ))}
        </ul>
      )}
    </form>
  )
}
