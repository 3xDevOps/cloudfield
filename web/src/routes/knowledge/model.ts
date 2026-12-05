// The Rules tab's mirror of the knowledge role checks in
// internal/memory/knowledge.go (mayActivate, KnowledgeInvalidate,
// reviseRule). The server decides; these only keep a button the server
// would refuse off the page.

import type { KnowledgeItem } from '@/lib/knowledge-types'
import { type Actor, allowed, isAdminRole } from '@/lib/permissions'

/** Whether actor may make item active, and so edit, supersede or withdraw it
 * once active: a workspace admin for any scope, its member for a member
 * rule, the session's owner for a session rule. Every change needs push. */
export function mayDecide(item: KnowledgeItem, actor: Actor, runOwner: (id: string) => string | undefined): boolean {
  if (!allowed('push', actor)) return false
  if (actor.role === null || isAdminRole(actor.role)) return true
  if (actor.id === null) return false
  if (item.scope === 'member') return item.scope_ref === actor.id
  if (item.scope === 'run') return item.scope_ref !== undefined && runOwner(item.scope_ref) === actor.id
  return false
}

/** Whether actor may edit or reject proposal item: whoever may make it
 * active, or its author. */
export function mayRetract(item: KnowledgeItem, actor: Actor, runOwner: (id: string) => string | undefined): boolean {
  if (mayDecide(item, actor, runOwner)) return true
  return allowed('push', actor) && actor.id !== null && item.owner_id === actor.id
}

/** A directive's choices of expiry; the server takes any within 24 hours of
 * its own clock, so the longest leaves room for a client clock ahead of it. */
export const directiveHours = [1, 4, 8, 12] as const
