import { VList } from 'virtua'
import { ListRow } from '@/components/ui/list-row'
import { cn } from '@/lib/utils'
import type { FileStatus, PatchFile } from '@/routes/diff/parse'
import { Counts } from '@/routes/diff/patch-view'
import { FileIcon } from '@/routes/files/file-icon'

// A modified file, the usual case, carries no letter.
const glyph: Record<FileStatus, { letter?: string; tone: string; word: string }> = {
  added: { letter: 'A', tone: 'bg-diff-add-bg text-diff-add', word: 'added' },
  deleted: { letter: 'D', tone: 'bg-diff-del-bg text-diff-del', word: 'deleted' },
  modified: { tone: '', word: 'modified' },
  binary: { letter: 'B', tone: 'bg-soft text-muted', word: 'binary' },
}

export function ChangedFileRow({
  file,
  selected = false,
  counts = true,
  inset = false,
  onOpen,
}: {
  file: { path: string; status?: FileStatus; additions: number; deletions: number }
  selected?: boolean
  counts?: boolean
  /** Indents the row's content, not its hit area, under a disclosure arrow. */
  inset?: boolean
  onOpen: (path: string) => void
}) {
  const slash = file.path.lastIndexOf('/')
  const status = file.status && glyph[file.status]
  return (
    <ListRow
      selected={selected}
      title={file.path}
      onClick={() => onOpen(file.path)}
      leading={<span className={cn('flex shrink-0', inset && 'ml-3.5')}><FileIcon name={file.path} /></span>}
      trailing={(status?.letter || counts) ? (
        <span className="flex items-center gap-2">
          {status?.letter && (
            <span aria-hidden className={cn('rounded-chip px-1 font-code text-ui-xs leading-4', status.tone)}>{status.letter}</span>
          )}
          {counts && <Counts additions={file.additions} deletions={file.deletions} />}
        </span>
      ) : undefined}
    >
      {file.path.slice(slash + 1)}
      {slash > 0 && <span className="ml-1.5 text-ui-sm text-muted">{file.path.slice(0, slash)}</span>}
      {status && <span className="sr-only">, {status.word}</span>}
    </ListRow>
  )
}

const virtualFiles = 100

export function FileList({
  files,
  current,
  onJump,
}: {
  files: PatchFile[]
  current: string | null
  onJump: (path: string) => void
}) {
  const row = (file: PatchFile) => (
    <ChangedFileRow file={file} selected={file.path === current} onOpen={onJump} />
  )
  return (
    <nav aria-label="Changed files" className="hidden w-56 shrink-0 overflow-y-auto border-r border-seam bg-canvas p-1.5 @min-[780px]:block">
      {files.length > virtualFiles ? (
        <VList role="list" data={files}>
          {(file) => <div role="listitem">{row(file)}</div>}
        </VList>
      ) : (
        <ul>
          {files.map((file) => (
            <li key={file.path}>{row(file)}</li>
          ))}
        </ul>
      )}
    </nav>
  )
}
