type Command = (argv: string[]) => { status: number | null; stdout: string; stderr: string }

export function stopRunVMs(run: string, root: Command): void {
  const dir = `${run}/data/vm`
  const probe = root(['test', '-d', dir])
  if (probe.status === 1 && !probe.stderr) return
  if (probe.status !== 0) throw new Error(`inspect ${dir}: ${probe.stderr}`)
  const call = (args: string[]) => {
    const result = root(args)
    if (result.status !== 0) throw new Error(`${args.join(' ')}: ${result.stderr}`)
    return result.stdout
  }
  const keys = call(['find', dir, '-mindepth', '1', '-maxdepth', '1', '-type', 'd', '-printf', '%f\\0'])
  for (const key of keys.split('\0')) {
    if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(key) || key === 'images') continue
    const unit = `cloudfield-vm-${key}.service`
    // Keys can recur on another server. Match the monitor's directory too.
    const exec = call(['systemctl', 'show', '--property=ExecStart', '--value', unit]).trim()
    if (!exec) continue
    if (!exec.includes(` vm-monitor ${dir}/${key} ;`)) throw new Error(`cannot confirm ${unit} belongs to ${run}`)
    call(['systemctl', 'stop', unit])
  }
}
