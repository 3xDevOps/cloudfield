import { AppWindow, ArrowUpRight, ChevronDown, Plus, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuRadioGroup, MenuRadioItem, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { normalize, presets, same, type BenchLayout } from '@/components/workbench/layout'
import type { Bench } from '@/components/workbench/workbench'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/** A small picture of a layout: the chat at the left, then each column of panels. */
function Pictogram({ layout, large = false }: { layout: BenchLayout; large?: boolean }) {
  const side = layout.columns.length ? Math.min(Math.max(layout.side, 0.32), 0.66) : 0
  const scale = layout.split.reduce((total, item) => total + item, 0)
  return (
    <span aria-hidden className={cn('flex shrink-0 gap-px rounded-xs p-0.5 ring-1 ring-current/40 ring-inset', large ? 'h-6.75 w-10' : 'h-4.25 w-6.5')}>
      <span className="min-w-0 rounded-xs bg-current/20" style={{ flexGrow: 1 - side, flexBasis: 0 }} />
      {layout.columns.map((column, index) => (
        <span key={index} className="flex min-w-0 flex-col gap-px" style={{ flexGrow: (layout.split[index] / scale) * side, flexBasis: 0 }}>
          {column.map((id) => <span key={id} className="min-h-0 rounded-xs bg-current/45" style={{ flexGrow: layout.rows[id] ?? 1, flexBasis: 0 }} />)}
        </span>
      ))}
    </span>
  )
}

function LayoutMenu({ bench }: { bench: Bench }) {
  const saved = useStore((s) => s.savedBenches)
  const setSaved = useStore((s) => s.setSavedBenches)
  const { config, layout, geo, big, named } = bench
  const known = new Set(config.panels.map((panel) => panel.id))
  const choices = presets.filter((item) => item.layout.columns.flat().every((id) => known.has(id)))
  const current = big ? undefined : [...choices.map((item) => ({ key: item.id, layout: normalize(item.layout, known) })), ...saved.map((item, index) => ({ key: `saved:${index}`, layout: item }))].find((item) => same(item.layout, layout))?.key
  const choose = (next: BenchLayout, name: string) => bench.apply(next, next.columns.flat(), name)
  return (
    <Menu>
      <MenuTrigger asChild>
        <Button variant="ghost" size="sm" hint="Layout presets" className="ml-1.5 gap-1.75 px-1.75 aria-expanded:bg-hover aria-expanded:text-text">
          <Pictogram layout={layout} />
          <span data-fold="layout" className="@max-[1000px]/views:sr-only">Layout</span>
          <ChevronDown aria-hidden className="size-3" />
        </Button>
      </MenuTrigger>
      <MenuContent align="end" className="w-73">
        <MenuLabel>Layout</MenuLabel>
        <MenuRadioGroup value={current ?? ''}>
          {choices.map((item) => (
            <MenuRadioItem key={item.id} value={item.id} icon={<Pictogram layout={normalize(item.layout, known)} large />} description={item.note} onSelect={() => choose(normalize(item.layout, known), item.label)}>
              {item.label}
            </MenuRadioItem>
          ))}
          {saved.length > 0 && (
            <>
              <MenuSeparator />
              <MenuLabel>Saved</MenuLabel>
              {saved.map((item, index) => {
                const name = item.columns.flat().map(named).join(', ')
                return (
                  <div key={index} className="flex items-center">
                    <MenuRadioItem value={`saved:${index}`} icon={<Pictogram layout={item} large />} className="min-w-0 flex-1" onSelect={() => choose(normalize(item, known), name)}>
                      <span className="truncate">{name}</span>
                    </MenuRadioItem>
                    <MenuItem
                      aria-label={`Remove ${name}`}
                      className="size-8 shrink-0 justify-center px-0 text-icon-faint data-highlighted:text-text"
                      onSelect={(event) => {
                        event.preventDefault()
                        setSaved(saved.filter((other) => other !== item))
                      }}
                    >
                      <X aria-hidden />
                    </MenuItem>
                  </div>
                )
              })}
            </>
          )}
        </MenuRadioGroup>
        {config.panels.some((panel) => panel.window) && <MenuSeparator />}
        {config.panels.map((panel) => panel.window && (
          <MenuItem key={panel.id} icon={<AppWindow aria-hidden />} onSelect={panel.window.back}>Move {panel.label} back here</MenuItem>
        ))}
        <MenuSeparator />
        <MenuItem
          icon={<Plus aria-hidden />}
          disabled={!layout.columns.length || saved.some((item) => same(item, layout))}
          onSelect={() => setSaved([...saved, layout])}
        >
          Save this layout
        </MenuItem>
        {geo?.flat && <p className="px-2.25 pt-1.5 pb-1 text-ui-sm text-muted">Side by side comes back when the window is wider.</p>}
      </MenuContent>
    </Menu>
  )
}

/**
 * The session's panels as chips in one sunk track, after a rule, then the Layout menu. Any number can be on; a chip can
 * be dragged onto the workbench to open its panel there. While a panel is expanded, a chip shows its panel full size.
 */
export function PanelBar({ bench, onArrow }: { bench: Bench; onArrow: (tile: string | null) => void }) {
  const { config, big, order } = bench
  if (!config.panels.length) return null
  return (
    <>
      <span aria-hidden className="mx-1.5 h-4.5 w-px shrink-0 bg-seam" />
      <div role="group" aria-label="Panels" className="flex shrink-0 items-center gap-0.5 rounded-control bg-soft p-0.5 shadow-sunk ring-1 ring-seam">
        {config.panels.map((panel) => {
          const on = panel.own || (big ? big === panel.id : order.includes(panel.id))
          const tip = panel.own ? `${panel.label} is this tile's main view`
            : panel.window ? `${panel.label} is in its own window\nShow the window`
            : panel.arrow ? `${panel.label}\n${panel.arrow.where}`
            : big ? (on ? 'Back to layout / Esc' : `Show ${panel.label}`)
            : `${on ? 'Close' : 'Open'} ${panel.label}${panel.keys ? ` / ${panel.keys}` : ''}`
          return (
            <Button
              key={panel.id}
              variant="ghost"
              size="card"
              hint={tip}
              data-panel={panel.id}
              aria-pressed={on}
              aria-label={panel.window ? `${panel.label}, in its own window` : panel.label}
              aria-disabled={panel.own || undefined}
              onPointerDown={panel.own || panel.window ? undefined : bench.startMove(panel.id, true)}
              onClick={panel.own && !panel.window ? undefined : () => bench.toggle(panel.id)}
              {...(panel.arrow && {
                onPointerEnter: () => onArrow(panel.arrow!.tile),
                onPointerLeave: () => onArrow(null),
                onFocus: () => onArrow(panel.arrow!.tile),
                onBlur: () => onArrow(null),
              })}
              className="relative min-w-0 touch-none rounded-chip pr-2.25 pl-2 font-normal aria-disabled:cursor-default aria-disabled:not-aria-busy:opacity-100 @max-[760px]/views:px-1.75"
            >
              <panel.Icon aria-hidden />
              <span data-fold="chips" className="min-w-0 truncate @max-[760px]/views:hidden">{panel.label}</span>
              {panel.count !== undefined && <span data-fold="chips" className="text-ui-sm text-icon-faint tabular-nums in-aria-pressed:text-text @max-[760px]/views:hidden">{panel.count}</span>}
              {panel.window && <AppWindow aria-hidden className="size-3! text-text" />}
              {!panel.window && panel.arrow && <ArrowUpRight aria-hidden className="absolute top-0.5 right-0.5 size-2.5 text-muted" />}
            </Button>
          )
        })}
      </div>
      <LayoutMenu bench={bench} />
    </>
  )
}
