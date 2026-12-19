import { type RefObject, useId, useRef, useState } from 'react'
import { ChevronRight } from '@/components/icons'
import { SearchField } from '@/components/ui/input'
import { Kbd } from '@/components/ui/kbd'
import { ListRow } from '@/components/ui/list-row'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { shortcutLabel } from '@/lib/keybindings'
import { type Category, categories, groups, search, type SettingEntry } from '@/routes/settings/registry'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

const row = 'h-(--row-height) text-muted hover:text-text data-selected:font-medium data-selected:text-text'

export function SettingsNav({ input, shown, visible, current, phone, onSearch }: {
  input: RefObject<HTMLInputElement | null>
  shown: SettingEntry[]
  visible: Category[]
  current?: string
  phone: boolean
  onSearch: (query: string) => void
}) {
  const navigate = useStore((s) => s.navigate)
  const singleKeys = useStore((s) => s.singleKeyShortcuts)
  const [query, setInput] = useState('')
  const setQuery = (value: string) => {
    setInput(value)
    onSearch(value)
  }
  const results = useRef<HTMLDivElement>(null)
  const id = useId()
  const hits = query.trim() ? search(query, shown) : null
  const titles = new Map(categories.map((category) => [category.id, category.title]))

  const open = (entry: SettingEntry) => {
    setQuery('')
    if (entry.link) navigate(entry.link.name, entry.link.params?.(useStore.getState().activeWorkspace))
    else navigate('settings', { section: entry.id })
  }
  const trailing = phone ? <ChevronRight /> : undefined

  return (
    <nav aria-label="Settings" className="relative flex min-w-0 flex-col gap-2 px-2.5 pt-3 pb-4">
      <SlidingIndicator activeKey={current} className="rounded-control bg-selection" />
      <div role="search" className="flex flex-col gap-1">
        <SearchField
          ref={input}
          aria-label="Search settings"
          placeholder="Search settings"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return
            if (e.key === 'Enter' && hits?.[0]) open(hits[0])
            else if (e.key === 'ArrowDown') {
              e.preventDefault()
              results.current?.querySelector('button')?.focus()
            } else if (e.key === 'Escape') {
              e.stopPropagation()
              if (query) setQuery('')
              else input.current?.blur()
            }
          }}
          // Children replace the browser's clear button, so the keycap leaves once there is text to clear.
          children={!phone && singleKeys && !query ? <Kbd aria-hidden className="pointer-events-none absolute right-2">{shortcutLabel('settings-search')}</Kbd> : undefined}
        />
        {hits && (
          <p role="status" className="px-2 pt-1 text-ui-sm text-muted">
            {hits.length === 0 ? `No settings match “${query.trim()}”` : `${hits.length} ${hits.length === 1 ? 'setting' : 'settings'}`}
          </p>
        )}
      </div>
      {hits ? (
        <div ref={results} aria-label="Search results" role="group" className="flex flex-col gap-px">
          {hits.map((entry) => (
            <ListRow key={entry.id} className={cn(row, 'h-auto coarse:h-auto coarse:min-h-11 [&>button]:py-1.5')} onClick={() => open(entry)}>
              <span className="block whitespace-normal">{entry.label}</span>
              <span className="block text-ui-sm text-muted">{titles.get(entry.category)}</span>
            </ListRow>
          ))}
        </div>
      ) : groups.map((group, index) => {
        const items = visible.filter((category) => category.group === group)
        if (items.length === 0) return null
        return (
          <div key={group} role="group" aria-labelledby={`${id}-${index}`} className="flex flex-col gap-px">
            <p id={`${id}-${index}`} className="flex h-7.5 items-center px-2 text-ui-sm text-icon-faint">{group}</p>
            {items.map(({ id: categoryID, title, Icon }) => (
              <ListRow
                key={categoryID}
                data-settings-category={categoryID}
                data-indicator-key={categoryID}
                className={cn(row, 'bg-transparent')}
                selected={categoryID === current}
                aria-current={categoryID === current ? 'page' : undefined}
                leading={<Icon />}
                trailing={trailing}
                onClick={() => navigate('settings', { section: categoryID })}
              >
                {title}
              </ListRow>
            ))}
          </div>
        )
      })}
    </nav>
  )
}
