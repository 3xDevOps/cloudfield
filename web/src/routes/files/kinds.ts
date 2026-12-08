export type FileKind = 'image' | 'svg' | 'pdf' | 'video' | 'audio' | 'csv' | 'tsv' | 'markdown' | 'notebook' | 'text'

const extensions: Record<Exclude<FileKind, 'text'>, string[]> = {
  image: ['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico'],
  svg: ['svg'],
  pdf: ['pdf'],
  video: ['mp4', 'm4v', 'webm', 'mov', 'ogv'],
  audio: ['mp3', 'wav', 'ogg', 'oga', 'opus', 'm4a', 'aac', 'flac'],
  csv: ['csv'],
  tsv: ['tsv'],
  markdown: ['md', 'markdown'],
  notebook: ['ipynb'],
}

const byExtension = new Map(Object.entries(extensions).flatMap(([kind, list]) => list.map((ext) => [ext, kind as FileKind])))

export function fileKind(path: string): FileKind {
  return byExtension.get(/\.([^./]+)$/.exec(path)?.[1].toLowerCase() ?? '') ?? 'text'
}
