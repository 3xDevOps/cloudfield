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

const extension = (path: string) => /\.([^./]+)$/.exec(path)?.[1].toLowerCase() ?? ''

export function fileKind(path: string): FileKind {
  return byExtension.get(extension(path)) ?? 'text'
}

const blobTypes: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  avif: 'image/avif',
  bmp: 'image/bmp',
  ico: 'image/x-icon',
  pdf: 'application/pdf',
  mp4: 'video/mp4',
  m4v: 'video/mp4',
  webm: 'video/webm',
  mov: 'video/quicktime',
  ogv: 'video/ogg',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  ogg: 'audio/ogg',
  oga: 'audio/ogg',
  opus: 'audio/ogg',
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  flac: 'audio/flac',
}

/** The type of a blob holding path's bytes. A blob URL opened as a page runs
 * with the dashboard's origin, so no type a browser renders as a document
 * (HTML, SVG, XML, text) is ever given, and an untyped blob would be sniffed. */
export const blobType = (path: string) => blobTypes[extension(path)] ?? 'application/octet-stream'
