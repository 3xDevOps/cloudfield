/** A shell's name as its tab reads: the server names an unnamed shell `tab-N`, and keeps that id for its life. */
export function shellName(name: string): string {
  const numbered = /^tab-(\d+)$/.exec(name)
  return numbered ? `Shell ${numbered[1]}` : name
}
