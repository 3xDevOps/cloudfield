import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { GitHubConnection } from '@/components/github-connection'
import { Check, Globe, Lock, RefreshCw, Search } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { ListRow } from '@/components/ui/list-row'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { GitHubAccount, GitHubRepository } from '@/lib/types'

export type RepositoryChoice = { account: GitHubAccount; repo: GitHubRepository }

export function GitHubRepositoryPicker({ client, choice, onChange, children }: {
  client: Api
  choice: RepositoryChoice | null
  onChange: (choice: RepositoryChoice | null) => void
  children?: (repositories: GitHubRepository[]) => ReactNode
}) {
  const [connected, setConnected] = useState(false)
  const [account, setAccount] = useState<GitHubAccount | null>(null)
  const [repositories, setRepositories] = useState<GitHubRepository[]>([])
  const [nextPage, setNextPage] = useState<number>()
  const [query, setQuery] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const generation = useRef(0)
  useLayoutEffect(() => () => { generation.current += 1 }, [client])

  function clear() {
    generation.current += 1
    setAccount(null)
    setRepositories([])
    setNextPage(undefined)
    onChange(null)
    setLoading(false)
    setError(null)
  }

  async function load(page?: number) {
    if (!page) clear()
    const request = ++generation.current
    setLoading(true)
    setError(null)
    try {
      const result = await client.githubRepositories(page)
      if (request !== generation.current) return
      if (page && account && result.account.id !== account.id) {
        clear()
        setError('The GitHub account changed. Reload repositories and choose again.')
        return
      }
      setAccount(result.account)
      setRepositories((previous) => page ? [...previous, ...result.repositories.filter((repo) => !previous.some((item) => item.id === repo.id))] : result.repositories)
      setNextPage(result.next_page)
    } catch (cause) {
      if (request === generation.current) setError(message(cause))
    } finally {
      if (request === generation.current) setLoading(false)
    }
  }

  const filter = query.trim().toLowerCase()
  const visible = filter ? repositories.filter((repo) => repo.full_name.toLowerCase().includes(filter)) : repositories
  return <div className="flex min-w-0 flex-col gap-3">
    <GitHubConnection client={client} onConnected={() => { setConnected(true); void load() }} onDisconnected={() => { clear(); setConnected(false) }} />
    {connected && <>
      <div className="flex items-end gap-1.5">
        <FormField className="min-w-0 flex-1" label={<><Search aria-hidden className="mr-1.5 inline size-3.5" />Find a repository</>}>
          <Input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Filter by owner or name" autoComplete="off" />
        </FormField>
        <Button type="button" size="icon" label="Reload repositories" variant="ghost" disabled={loading} onClick={() => void load()}><RefreshCw /></Button>
      </div>
      {error && <p role="alert" className="break-words text-ui-sm text-state-failed">{error}</p>}
      {account && visible.length > 0 && <div role="group" aria-label="Repositories" className="max-h-48 overflow-y-auto rounded-control border border-seam bg-canvas p-1">
        {visible.map((repo) => <ListRow key={repo.id} selected={choice?.repo.id === repo.id} aria-pressed={choice?.repo.id === repo.id} title={repo.full_name}
          aria-label={`${repo.full_name} · ${repo.private ? 'Private' : 'Public'}`}
          leading={repo.private ? <Lock aria-hidden /> : <Globe aria-hidden />} trailing={choice?.repo.id === repo.id ? <Check aria-hidden /> : undefined}
          onClick={() => onChange({ repo, account })}>
          {repo.full_name}
        </ListRow>)}
      </div>}
      {loading && <p role="status" className="text-ui-sm text-muted">Loading repositories…</p>}
      {!loading && account && !repositories.length && <p>No accessible repositories were found for this account.</p>}
      {!loading && repositories.length > 0 && !visible.length && <p>No loaded repositories match. {nextPage ? 'Load more or change the filter.' : 'Change the filter.'}</p>}
      {nextPage && <Button type="button" size="sm" variant="secondary" disabled={loading} onClick={() => void load(nextPage)}>Load more</Button>}
      {!loading && !visible.length && <p className="text-ui-sm text-muted">Missing a repository? Check that your GitHub account has access, then reload the list.</p>}
      {children?.(repositories)}
    </>}
  </div>
}
