'use strict'

const fs = require('node:fs')
const path = require('node:path')

// macOS seals the CLI path into the bundle at build time. Linux and Windows
// record the installing CLI beside the app, including for prebuilt zips.
function boundCli(resourcesPath, manifest, platform = process.platform) {
  if (platform === 'darwin') {
    if (manifest.cloudfieldCliPath) return manifest.cloudfieldCliPath
    resourcesPath = path.join(require('node:os').homedir(), 'Library', 'Application Support', 'Cloudfield')
  }
  const file = path.join(resourcesPath, 'cloudfield-cli.json')
  let raw
  try {
    raw = fs.readFileSync(file, 'utf8')
  } catch (err) {
    if (err.code !== 'ENOENT') throw err
    return ''
  }
  let bound
  try {
    bound = JSON.parse(raw).path
  } catch (err) {
    throw new Error(`${file}: ${err.message}`)
  }
  if (typeof bound !== 'string' || !path.isAbsolute(bound)) {
    throw new Error(`${file}: "path" must be an absolute path`)
  }
  return bound
}

module.exports = { boundCli }
