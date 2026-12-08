import { type FileSource, fileTabFromSource, sourceKey } from '@/routes/files/sources'
import { useStore } from '@/store'

export function openTab(source: FileSource, path: string, _mode: 'preview' | 'pin'): string {
  const key = sourceKey(source, path)
  useStore.getState().openFileTab(fileTabFromSource(source, path, key))
  return key
}
