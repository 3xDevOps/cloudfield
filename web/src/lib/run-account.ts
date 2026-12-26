import { memberName } from '@/lib/member-name'
import type { Run } from '@/lib/types'
import { useStore } from '@/store'
import { useLoginsServer } from '@/store/hooks'

/** The added login a run is on: its name, or its id once the login is removed; '' on the default login. */
export function runLoginName(run: Pick<Run, 'account_login' | 'account_login_name'>): string {
  if (run.account_login_name) return run.account_login_name
  return run.account_login && run.account_login !== 'default' ? run.account_login : ''
}

/** The name of the member whose account a run spends, or null when it is the viewer's own. */
export function useRunAccountOwner(run: Run): string | null {
  const id = run.account_member_id || run.member_id
  const own = useStore((s) => s.info?.member.id === id)
  const owner = useStore((s) => memberName(s, id))
  return own ? null : owner
}

/** The account a run spends, when it is worth saying: an added login, a default login billed per use, or a run backed by a different member. */
export function useRunAccountWords(run: Run): string | null {
  const owner = useRunAccountOwner(run)
  const whose = owner === null ? 'your' : `${owner}'s`
  const login = runLoginName(run) || (run.account_login_per_use ? 'default' : '')
  if (login) return `On ${whose} account, login ${login}`
  return run.account_member_id && run.account_member_id !== run.member_id ? `On ${whose} account` : null
}

/** Who pays for a run on a login billed per use: "yours" or "Ada's" for a badge, and its title; null for any other run. */
export function useRunPayer(run: Run): { payer: string; title: string } | null {
  const owner = useRunAccountOwner(run)
  if (!run.account_login_per_use) return null
  const login = runLoginName(run)
  const whose = owner === null ? 'your' : `${owner}'s`
  return {
    payer: owner === null ? 'yours' : whose,
    title: `Billed per use to ${whose} account${login ? `, login ${login}` : ''}`,
  }
}

export function useRunAccountLine(run: Run): string | null {
  const words = useRunAccountWords(run)
  const loginsServer = useLoginsServer()
  const carries = run.account_login !== undefined || run.account_login_name !== undefined || run.account_login_per_use !== undefined
  return loginsServer || carries ? words : null
}
