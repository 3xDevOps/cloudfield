// Only the dashboard gets this bridge. Neither raw IPC nor Node reaches it,
// and preview guests have no preload.

'use strict'

const { contextBridge, ipcRenderer } = require('electron')

// The shell has no View menu, so Cmd (macOS) or Ctrl with =, + or - zooms the
// window and 0 resets it, matched on the character typed as browsers do. It
// listens after the page: a key the page already claimed, like terminal zoom,
// is left alone.
const zoomKeys = new Map([['=', 'in'], ['+', 'in'], ['-', 'out'], ['0', 'reset']])
window.addEventListener('keydown', (event) => {
  const command = process.platform === 'darwin' ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey
  const step = zoomKeys.get(event.key)
  if (event.defaultPrevented || !command || event.altKey || !step) return
  event.preventDefault()
  ipcRenderer.send('window:zoom', step)
})

// Which CLI built this shell. `cloudfield gui build` stamps its own version into
// the shell's package.json and main.js appends it to the renderer's argv: a
// sandboxed preload cannot read a file, and this is the documented way to
// hand a small value down. The SPA compares it with the CLI serving the
// gateway and says to rerun `cloudfield gui build` once the two have drifted.
const shellVersionFlag = '--cloudfield-shell-version='
const shellVersion = (process.argv || [])
  .find((arg) => arg.startsWith(shellVersionFlag))
  ?.slice(shellVersionFlag.length)

// Absent on darwin: the native traffic lights are kept there, and their
// absence is exactly how the SPA knows to reserve room for them instead of
// drawing buttons of its own.
const controls =
  process.platform === 'darwin'
    ? undefined
    : {
        minimize: () => ipcRenderer.send('window:minimize'),
        toggleMaximize: () => ipcRenderer.send('window:toggle-maximize'),
        close: () => ipcRenderer.send('window:close'),
        // x and y are the CSS pixel client coordinates of a right-click on
        // the SPA's title bar; there is no native window menu to open instead.
        showMenu: (x, y) => ipcRenderer.send('window:menu', { x, y }),
        isMaximized: () => ipcRenderer.invoke('window:is-maximized'),
        onMaximizedChange: (cb) => {
          const listener = (_event, maximized) => cb(maximized)
          ipcRenderer.on('window:maximized-change', listener)
          // Returned so a React effect can unsubscribe on unmount.
          return () => ipcRenderer.removeListener('window:maximized-change', listener)
        },
      }

contextBridge.exposeInMainWorld('cloudfieldDesktop', {
  platform: process.platform,
  preview: {
    command: (guestID, runID, request) => ipcRenderer.invoke('preview:command', guestID, runID, request),
    onWindowBlur: (cb) => {
      const listener = () => cb()
      ipcRenderer.on('window:blur', listener)
      return () => ipcRenderer.removeListener('window:blur', listener)
    },
    onWindowFocus: (cb) => {
      const listener = () => cb()
      ipcRenderer.on('window:focus', listener)
      return () => ipcRenderer.removeListener('window:focus', listener)
    },
  },
  // The onboarding wizard's Repository step asks for a folder on this
  // machine, which only the main process can browse.
  chooseFolder: () => ipcRenderer.invoke('dialog:choose-folder'),
  // A folder picked after chooseFolder gave up waiting for the chooser.
  onFolderChosen: (cb) => {
    const listener = (_event, path) => cb(path)
    ipcRenderer.on('dialog:folder-chosen', listener)
    return () => ipcRenderer.removeListener('dialog:folder-chosen', listener)
  },
  // The shell's Check for Updates… menu item.
  onCheckForUpdates: (cb) => {
    const listener = () => cb()
    ipcRenderer.on('updates:check', listener)
    return () => ipcRenderer.removeListener('updates:check', listener)
  },
  // An OS notification for an available update while the window is unfocused.
  notifyUpdate: (update) => ipcRenderer.send('updates:notify', update),
  readIgnored: (identity) => ipcRenderer.sendSync('attention:read-ignored', identity),
  saveIgnored: (identity, keys) => {
    if (Array.isArray(keys)) ipcRenderer.send('attention:save-ignored', identity, keys.length > 4096 ? keys.slice(-4096) : keys)
  },
  raise: () => ipcRenderer.send('window:raise'),
  setNeedsYouCount: (count) => ipcRenderer.send('attention:count', count),
  ...(shellVersion ? { shellVersion } : {}),
  ...(controls ? { controls } : {}),
})
