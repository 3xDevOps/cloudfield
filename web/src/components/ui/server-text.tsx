import type { ReactNode } from 'react'

const guides = 'https://github.com/cloudfield-ai/cloudfield/blob/main/'
const guide = /docs\/[a-z0-9-]+\.md(?:#[a-z0-9-]+)?/g

/** A server's words verbatim, with each guide it names (`docs/<file>.md#<anchor>`) a link to that guide. */
export function ServerText({ text }: { text: string }) {
  const parts: ReactNode[] = []
  let at = 0
  for (const match of text.matchAll(guide)) {
    parts.push(text.slice(at, match.index))
    parts.push(<a key={match.index} href={guides + match[0]} target="_blank" rel="noreferrer" className="text-accent underline-offset-2 hover:underline">{match[0]}</a>)
    at = match.index + match[0].length
  }
  parts.push(text.slice(at))
  return <>{parts}</>
}
