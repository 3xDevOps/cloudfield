import { expect, test } from 'bun:test'
import { stopRunVMs } from './vmcleanup'

const run = '/tmp/cfv-Ab12Cd'

test('cleanup stops only monitors launched from the run directory', () => {
  const stopped: string[] = []
  expect(() => stopRunVMs(run, (args) => {
    let stdout = ''
    if (args[0] === 'find') stdout = 'images\0run-a\0terminal-b\0run-c\0'
    if (args[1] === 'show') {
      const key = args.at(-1)!.slice('cloudfield-vm-'.length, -'.service'.length)
      const base = key === 'run-c' ? run + 'x' : run
      stdout = `{ path=/bin/server ; argv[]=/bin/server vm-monitor ${base}/data/vm/${key} ; ignore_errors=no ; }`
    }
    if (args[1] === 'stop') stopped.push(args[2])
    return { status: 0, stdout, stderr: '' }
  })).toThrow('cannot confirm')
  expect(stopped).toEqual(['cloudfield-vm-run-a.service', 'cloudfield-vm-terminal-b.service'])
})

test('container cleanup needs no systemd', () => {
  stopRunVMs(run, (args) => {
    expect(args).toEqual(['test', '-d', run + '/data/vm'])
    return { status: 1, stdout: '', stderr: '' }
  })
})
