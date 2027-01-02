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
  /** ~/.local/bin/<name> exists but does not run: `link` is where a broken link points, absent for a plain file. */
  broken?: { link?: string }
  /** The same name elsewhere on PATH or where installers put commands. */
  found?: Candidate
  /** Other executables added to ~/.local/bin lately. */
  added: Candidate[]
}

const script = (name: string, minutes: number, known: string[]) => `name=${shellQuote(name)}
bin=$HOME/.local/bin
if [ -L "$bin/$name" ] && [ ! -e "$bin/$name" ]; then printf 'link\\t%s\\n' "$(readlink "$bin/$name")"
elif [ -f "$bin/$name" ] && [ ! -x "$bin/$name" ]; then printf 'plain\\n'; fi
more=$(timeout 10 bash -ic 'printf "\\nPATH=%s\\n" "$PATH"' 2>/dev/null </dev/null | sed -n 's/^PATH=//p' | tail -n 1)
IFS=:
for dir in $PATH $more $HOME/bin $HOME/.cargo/bin $HOME/go/bin $HOME/.bun/bin $HOME/.deno/bin $HOME/.npm-global/bin /usr/local/bin /opt/$name/bin; do
  [ "$dir" != "$bin" ] && [ -f "$dir/$name" ] && [ -x "$dir/$name" ] || continue
  printf 'found\\t%s\\n' "$dir/$name"
  break
done
printf 'home\\t%s\\n' "$HOME"
find "$bin" -maxdepth 1 ! -name "$name" ! -type d -mmin -${minutes}${known.map((other) => ` ! -name ${shellQuote(other)}`).join('')} 2>/dev/null | while read -r file; do
  [ -f "$file" ] && [ -x "$file" ] && printf 'added\\t%s\\n' "$file"
done | head -n 5
exit 0`

const place = 'mkdir -p ~/.local/bin'

const inHome = (path: string) => (path.startsWith('~/') ? `~/${shellQuote(path.slice(2))}` : shellQuote(path))

/** Looks for `name` where an installer may have left it, and for what was added in the last `minutes` that is not one of `known`. */
export async function findExecutable(client: Pick<Api, 'terminalExec'>, name: string, minutes: number, known: string[]): Promise<Lookup> {
  const { exit_code, stdout, stderr } = await client.terminalExec(script(name, minutes, known))
  if (exit_code !== 0) throw new Error(stderr.trim() || `the search exited ${exit_code}`)
  const rows = stdout.split('\n').map((line) => line.split('\t'))
  const values = (kind: string) => rows.filter((row) => row[0] === kind).map((row) => row[1] ?? '')
  const home = values('home')[0]
  const link = inHome(`~/.local/bin/${name}`)
  const candidate = (full: string): Candidate => {
    if (home && full.startsWith(`${home}/`)) {
      const path = `~/${full.slice(home.length + 1)}`
      return { path, outsideHome: false, command: `${path.startsWith('~/.local/bin/') ? '' : `${place} && `}ln -sf ${inHome(path)} ${link}` }
    }
    // agent.list follows links inside the home only, so one from outside gets a script that runs it.
    return { path: full, outsideHome: true, command: `${place} && printf '#!/bin/sh\\nexec %s "$@"\\n' ${shellQuote(shellQuote(full))} > ${link} && chmod +x ${link}` }
  }
  const found = values('found')[0]
  const broken = values('link')
  return {
    ...(broken.length ? { broken: { link: broken[0] } } : rows.some((row) => row[0] === 'plain') ? { broken: {} } : {}),
    ...(found ? { found: candidate(found) } : {}),
    added: values('added').map(candidate),
  }
}
