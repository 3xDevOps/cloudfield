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

const json = /\.json[c5l]?$/i
const archive = /\.(?:zip|tar|gz|tgz|bz2|xz|zst|7z|rar|jar)$/i
const code = /\.(?:[cm]?[jt]sx?|go|py|rb|rs|java|kt|swift|c|h|cc|cpp|hpp|cs|php|sh|bash|zsh|fish|lua|sql|vue|svelte|html?|css|scss|toml|ya?ml|xml|proto|tf|nix|ex|exs|zig|dart|scala|clj)$/i

export function FileIcon({ name }: { name: string }) {
  const kind = fileKind(name)
  const Icon = kind !== 'text' ? byKind[kind] : json.test(name) ? FileJson : archive.test(name) ? FileArchive : code.test(name) ? FileCode : File
  return <Icon aria-hidden />
}
