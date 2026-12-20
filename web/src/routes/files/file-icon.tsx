import { File, FileArchive, FileAudio, FileCode, FileImage, FileJson, FileSpreadsheet, FileText, FileVideo, type LucideIcon } from '@/components/icons'
import { type FileKind, fileKind } from '@/routes/files/kinds'

const byKind: Record<Exclude<FileKind, 'text'>, LucideIcon> = {
  image: FileImage,
  svg: FileImage,
  pdf: FileText,
  video: FileVideo,
  audio: FileAudio,
  csv: FileSpreadsheet,
  tsv: FileSpreadsheet,
  markdown: FileText,
  notebook: FileCode,
}

// Code, data and media each take a series colour that no state uses; documents and archives stay quiet.
const media = 'text-series-5'
const data = 'text-series-3'
const code = 'text-series-1'
const tint: Partial<Record<FileKind, string>> = { image: media, svg: media, video: media, audio: media, csv: data, tsv: data, notebook: data }

const json = /\.json[c5l]?$/i
const archive = /\.(?:zip|tar|gz|tgz|bz2|xz|zst|7z|rar|jar)$/i
const source = /\.(?:[cm]?[jt]sx?|go|py|rb|rs|java|kt|swift|c|h|cc|cpp|hpp|cs|php|sh|bash|zsh|fish|lua|sql|vue|svelte|html?|css|scss|toml|ya?ml|xml|proto|tf|nix|ex|exs|zig|dart|scala|clj)$/i

export function FileIcon({ name }: { name: string }) {
  const kind = fileKind(name)
  if (kind !== 'text') {
    const Icon = byKind[kind]
    return <Icon aria-hidden className={tint[kind]} />
  }
  if (json.test(name)) return <FileJson aria-hidden className={data} />
  if (archive.test(name)) return <FileArchive aria-hidden />
  if (source.test(name)) return <FileCode aria-hidden className={code} />
  return <File aria-hidden />
}
