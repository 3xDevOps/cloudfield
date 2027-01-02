import type { Api } from '@/lib/api'
import { shellQuote } from '@/lib/shell'

/** An executable that could be the agent's, and the command that puts it in ~/.local/bin under the name sessions look for. */
export interface Candidate {
  /** Its path, with the home directory as ~. */
  path: string
  command: string
  /** Outside the home directory, where new sessions have it only from a saved Environment. */
  outsideHome: boolean
}

export interface Lookup {
  /** ~/.local/bin/<name> exists but no session can run it: a broken link to `link`, a link to `outside` the home, or a plain file. */
  broken?: { link?: string; outside?: string }
  /** The same name elsewhere on PATH or where installers put commands. */
  found?: Candidate
  /** Other executables added to ~/.local/bin lately. */
  added: Candidate[]
}

// Every path comes with the file it leads to, as agent.list follows links inside the home only.
const script = (name: string, minutes: number, known: string[]) => `name=${shellQuote(name)}
bin=$HOME/.local/bin
show() { printf '%s\\t%s\\t%s\\n' "$1" "$2" "$(readlink -f "$2")"; }
show home "$HOME"
if [ -L "$bin/$name" ] && [ ! -e "$bin/$name" ]; then printf 'link\\t%s\\n' "$(readlink "$bin/$name")"
elif [ -f "$bin/$name" ] && [ ! -x "$bin/$name" ]; then printf 'plain\\n'
elif [ -f "$bin/$name" ]; then show here "$bin/$name"; fi
more=$(timeout 10 bash -ic 'printf "\\nPATH=%s\\n" "$PATH"' 2>/dev/null </dev/null | sed -n 's/^PATH=//p' | tail -n 1)
IFS=:
for dir in $PATH $more $HOME/bin $HOME/.cargo/bin $HOME/go/bin $HOME/.bun/bin $HOME/.deno/bin $HOME/.npm-global/bin /usr/local/bin /opt/$name/bin; do
  [ "$dir" != "$bin" ] && [ -f "$dir/$name" ] && [ -x "$dir/$name" ] || continue
  show found "$dir/$name"
  break
done
# An unpacked archive keeps its files' old times, so the change time tells what is new where find knows it.
added() { find "$bin" -maxdepth 1 ! -type d "$1" -${minutes} ! -name "$name"${known.map((other) => ` ! -name ${shellQuote(other)}`).join('')} 2>/dev/null; }
{ added -cmin || added -mmin; } | while read -r file; do
  [ -f "$file" ] && [ -x "$file" ] && show added "$file"
done | head -n 5
exit 0`

const place = 'mkdir -p ~/.local/bin'

const inHome = (path: string) => (path.startsWith('~/') ? `~/${shellQuote(path.slice(2))}` : shellQuote(path))

/** Looks for `name` where an installer may have left it, and for what was added in the last `minutes` that is not one of `known`. */
export async function findExecutable(client: Pick<Api, 'terminalExec'>, name: string, minutes: number, known: string[]): Promise<Lookup> {
  const { exit_code, stdout, stderr } = await client.terminalExec(script(name, minutes, known))
  if (exit_code !== 0) throw new Error(stderr.trim() || `the search exited ${exit_code}`)
  const rows = stdout.split('\n').map((line) => line.split('\t'))
  const values = (kind: string) => rows.filter((row) => row[0] === kind).map((row) => ({ path: row[1] ?? '', file: row[2] ?? '' }))
  const home = values('home')[0]
  const link = inHome(`~/.local/bin/${name}`)
  const candidate = ({ path: full, file }: { path: string; file: string }): Candidate => {
    const path = home && full.startsWith(`${home.path}/`) ? `~/${full.slice(home.path.length + 1)}` : full
    if (path !== full && home && file.startsWith(`${home.file}/`)) {
      return { path, outsideHome: false, command: `${path.startsWith('~/.local/bin/') ? '' : `${place} && `}ln -sf ${inHome(path)} ${link}` }
    }
    // One whose file is outside the home gets a script that runs it by the path it was found at, since some look at the name they are
    // called by. What is there now goes first: writing through a link would
    // overwrite the executable itself.
    return { path, outsideHome: true, command: `${place} && rm -f ${link} && printf '#!/bin/sh\\nexec %s "$@"\\n' ${shellQuote(shellQuote(full))} > ${link} && chmod +x ${link}` }
  }
  const here = values('here')[0]
  const found = here ?? values('found')[0]
  const broken = values('link')[0]
  return {
    ...(here ? { broken: { outside: here.file } } : broken ? { broken: { link: broken.path } } : rows.some((row) => row[0] === 'plain') ? { broken: {} } : {}),
    ...(found ? { found: candidate(here ? { path: here.file, file: here.file } : found) } : {}),
    added: values('added').map(candidate),
  }
}
