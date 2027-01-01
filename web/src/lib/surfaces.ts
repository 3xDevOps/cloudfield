import {
  BookMarked,
  Bot,
  ChartColumn,
  ClipboardCheck,
  Compass,
  FolderGit2,
  FolderTree,
  History,
  House,
  Linear,
  ScrollText,
  Settings,
  SquareTerminal,
  Users,
  Zap,
  type LucideIcon,
} from '@/components/icons'
import type { Capability } from '@/lib/capability'

interface Surface {
  /** The route name `navigate` takes. */
  name: string
  label: string
  Icon: LucideIcon
  /** `nav` rows sit in the header, `admin` rows at the sidebar's bottom,
   * `view` pages are a view of another page that the palette still reaches,
   * and `link` pages are reached only from a link elsewhere in the dashboard. */
  place: 'nav' | 'admin' | 'view' | 'link'
  keywords?: string
  tabs?: string[]
}

export function surfaces(cap: Capability): Surface[] {
  const list: Surface[] = [{ name: 'board', label: 'Home', Icon: House, place: 'nav' }]
  if (cap.hasMethod('run.review'))
    list.push({ name: 'review', label: 'Review', Icon: ClipboardCheck, place: 'nav', keywords: 'Finished sessions decide mark complete' })
  if (cap.hasMethod('agent.list'))
    list.push({ name: 'agents', label: 'Agents', Icon: Bot, place: 'nav', keywords: 'Agent config files configuration' })
  if (cap.hasWS('terminal'))
    list.push({ name: 'environment', label: 'Environment', Icon: SquareTerminal, place: 'nav', keywords: 'terminal shell console container sandbox' })
  if (cap.hasMethod('files.tree') || cap.hasMethod('home.tree'))
    list.push({ name: 'files', label: 'Files', Icon: FolderTree, place: 'nav' })
  if (cap.hasMethod('memory.search'))
    list.push({ name: 'memory', label: 'Memory', Icon: BookMarked, place: 'nav', keywords: 'Team memory notes brief pins', tabs: ['knowledge'] })
  if (cap.hasMethod('knowledge.list') && cap.knowledgeOn)
    list.push({ name: 'knowledge', label: 'Knowledge', Icon: ScrollText, place: 'view', keywords: 'Rules directives proposals hold' })
  if (cap.hasMethod('template.save'))
    list.push({ name: 'templates', label: 'Automations', Icon: Zap, place: 'nav', keywords: 'templates schedules' })
  // A server older than insights.get still reports disk use, which Insights › System shows.
  if (cap.hasMethod('insights.get') || cap.hasMethod('server.disk'))
    list.push({ name: 'insights', label: 'Insights', Icon: ChartColumn, place: 'nav', keywords: 'Statistics outcomes' })
  if (cap.hasMethod('workspace.timeline'))
    list.push({ name: 'timeline', label: 'Activity', Icon: History, place: 'nav', keywords: 'log history events timeline' })
  if (cap.hasMethod('linear.issues') && cap.linearConnected)
    list.push({ name: 'linear', label: 'Linear', Icon: Linear, place: 'nav', keywords: 'issues tickets assigned' })
  if (cap.hasMethod('workspace.list'))
    list.push({ name: 'workspaces', label: 'Manage workspaces', Icon: FolderGit2, place: 'admin', tabs: ['workspace'], keywords: 'repository environment access owner' })
  if (cap.hasMethod('member.list'))
    list.push({ name: 'members', label: 'Members', Icon: Users, place: 'admin', keywords: 'invite people team roles devices' })
  list.push({ name: 'settings', label: 'Settings', Icon: Settings, place: 'admin', keywords: 'preferences options' })
  if (cap.hasLocal('link.status') || (cap.hasMethod('member.git') && cap.hasMethod('agent.list')))
    list.push({ name: 'onboarding', label: 'Onboarding', Icon: Compass, place: 'link' })
  return list
}

const everything: Capability = { hasMethod: () => true, hasLocal: () => true, hasWS: () => true, linearConnected: true, knowledgeOn: true }

export function pageOf(name: string): string {
  return surfaces(everything).find((surface) => surface.tabs?.includes(name))?.name ?? name
}

/** A page this gateway or member is not offered, such as a stale shared link.
 * The Linear page stays reachable without a key; it explains how to connect. */
export function withheld(name: string, cap: Capability): boolean {
  const named = (list: Surface[]) => list.some((surface) => surface.name === name)
  return named(surfaces(everything)) && !named(surfaces({ ...cap, linearConnected: true }))
}
