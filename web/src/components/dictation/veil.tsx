import { TextareaMirror } from '@/components/textarea-mirror'

/** Dims `start` to `end` of `body` in `box`, the words a dictation is still hearing. */
export function DictationVeil({ box, body, start, end }: { box: HTMLTextAreaElement; body: string; start: number; end: number }) {
  // 40% of the background over the text lands near the icon-faint token in both themes.
  const fill = 'color-mix(in srgb, var(--backdrop) 40%, transparent)'
  return <TextareaMirror box={box} body={body} ranges={[{ start, end, fill }]} slot="dictation-veil" rangeSlot="dictation-live" />
}
