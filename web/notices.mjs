// Build from the installed production graph (including nested versions), not
// every package in a developer's node_modules or the build-time test tools.
import { existsSync, readFileSync, readdirSync, realpathSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve, sep } from 'node:path'

const root = realpathSync('.')
const packages = new Map()
function collect(dir, pkg) {
  const required = pkg.dependencies ?? {}
  const names = new Set([...Object.keys(required), ...Object.keys(pkg.peerDependencies ?? {})])
  for (const name of names) {
    let parent = dir
    let manifest
    while (parent === root || parent.startsWith(root + sep)) {
      const candidate = join(parent, 'node_modules', name, 'package.json')
      if (existsSync(candidate)) {
        manifest = realpathSync(candidate)
        break
      }
      parent = dirname(parent)
    }
    if (!manifest) {
      if (name in required && !(name in (pkg.optionalDependencies ?? {}))) throw new Error(`Missing ${name} for ${pkg.name}`)
      continue
    }
    if (!manifest.startsWith(resolve('node_modules') + sep)) throw new Error(`External package: ${name}`)
    const path = dirname(manifest)
    if (packages.has(path)) continue
    const dep = JSON.parse(readFileSync(manifest, 'utf8'))
    packages.set(path, dep)
    collect(path, dep)
  }
}
collect(root, JSON.parse(readFileSync('package.json', 'utf8')))

const notices = [readFileSync('../NOTICE', 'utf8'), readFileSync('../LICENSE', 'utf8')]
function include(dir, pattern, recursive = false) {
  for (const file of readdirSync(dir, { withFileTypes: true, recursive })) {
    if (!file.isFile() || !pattern.test(file.name)) continue
    const path = join(file.parentPath, file.name)
    notices.push(path.slice(dir.length + 1), readFileSync(path, 'utf8'))
  }
}
include('public/fonts', /^LICENSE-/)
// Releases whose npm tarballs omit the license at package root. Next and
// React supply their MIT texts through the parent projects, installed here.
const upstream = {
  '@next/env': 'node_modules/next/license.md',
  'client-only': 'node_modules/react/LICENSE',
  'react-remove-scroll-bar@2.3.8': 'licenses/react-remove-scroll-bar-2.3.8.txt',
  'victory-vendor@37.3.6': 'licenses/victory-vendor-37.3.6.txt',
}
for (const path of [...packages.keys()].sort()) {
  const { name, version, license } = packages.get(path)
  notices.push(`--- ${name}@${version} (${license ?? 'see package'}) ---`)
  const before = notices.length
  const legal = /^(licen[cs]e|copying|notice|third.party.notices?)([._-]|$)/i
  include(path, legal)
  if (before === notices.length) {
    const file = upstream[`${name}@${version}`] ?? upstream[name]
    if (!file) throw new Error(`Supply the missing license for ${name}@${version}`)
    notices.push(file, readFileSync(file, 'utf8'))
  }
  // These packages distribute additional licenses next to their vendored code.
  for (const subdir of ['lib-vendor', 'dist/compiled']) {
    const bundled = join(path, subdir)
    if (existsSync(bundled)) include(bundled, legal, true)
  }
}
writeFileSync('dist/third-party-notices.txt', notices.join('\n\n') + '\n')
