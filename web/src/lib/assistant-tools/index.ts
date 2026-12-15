import { core } from './core'
import { reads } from './reads'
import { daily } from './daily'
import type { ToolRow } from './row'

export const toolRows: Record<string, ToolRow> = {
  ...core,
  ...reads,
  ...daily,
}

function column<K extends keyof ToolRow>(key: K): Record<string, NonNullable<ToolRow[K]>> {
  return Object.fromEntries(Object.entries(toolRows).flatMap(([tool, row]) => (row[key] === undefined ? [] : [[tool, row[key]]])))
}

export const toolMethods = column('methods')
export const readTools = column('read')
export const phrases = column('phrase')
