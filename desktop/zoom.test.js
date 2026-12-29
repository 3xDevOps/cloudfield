'use strict'

const assert = require('node:assert/strict')
const { EventEmitter } = require('node:events')
const Module = require('node:module')
const { test, afterEach } = require('node:test')

let workArea
const screen = Object.assign(new EventEmitter(), {
  getPrimaryDisplay: () => ({ workArea }),
  getAllDisplays: () => [{ workArea }],
  getDisplayMatching: () => ({ workArea }),
})
const load = Module._load
Module._load = function (request, ...rest) {
  if (request === 'electron') return { screen }
  return load.call(this, request, ...rest)
}
const { initialSize, manageWindow } = require('./zoom')
Module._load = load

const platform = Object.getOwnPropertyDescriptor(process, 'platform')
afterEach(() => {
  Object.defineProperty(process, 'platform', platform)
  screen.removeAllListeners()
})

function fakeWindow(bounds, { os = 'linux', wayland = false, maximized = false } = {}) {
  Object.defineProperty(process, 'platform', { ...platform, value: os })
  let level = 0
  const win = Object.assign(new EventEmitter(), {
    bounds,
    minimum: [800, 480],
    buttons: null,
    maximized,
    webContents: Object.assign(new EventEmitter(), {
      getZoomLevel: () => level,
      setZoomLevel: (next) => { level = next },
      getZoomFactor: () => 1.2 ** level,
    }),
    getBounds() { return { ...this.bounds } },
    setBounds(next) { this.bounds = next },
    getMinimumSize() { return this.minimum },
    setMinimumSize(width, height) { this.minimum = [width, height] },
    isDestroyed: () => false,
    isMinimized: () => false,
    isMaximized() { return this.maximized },
    isFullScreen: () => false,
    setWindowButtonPosition(point) { this.buttons = point },
    level: () => level,
  })
  win.zoom = manageWindow(win, wayland)
  return win
}

test('starts inside the usable area in DIP, including short and narrow desktops', () => {
  workArea = { x: -2560, y: 48, width: 2560, height: 625 }
  assert.deepEqual(initialSize(), { width: 1280, height: 625, minWidth: 800, minHeight: 480 })
  workArea = { x: 0, y: 0, width: 760, height: 420 }
  const size = initialSize()
  assert.equal(size.width, 760)
  assert.equal(size.height, 420)
  assert.equal(size.minWidth, 760)
  assert.ok(size.minHeight < size.height)
})

test('zooming in grows the minimum size and the window with it', () => {
  workArea = { x: 0, y: 0, width: 1920, height: 1080 }
  const win = fakeWindow({ x: 1120, y: 0, width: 800, height: 480 })
  win.zoom('in')
  win.zoom('in')
  win.zoom('in')
  assert.equal(win.level(), 1.5)
  const factor = 1.2 ** 1.5
  assert.deepEqual(win.minimum, [Math.ceil(800 * factor), Math.ceil(480 * factor)])
  assert.ok(win.bounds.width / factor >= 800)
  assert.equal(win.bounds.x, 1920 - win.bounds.width)
  win.zoom('reset')
  assert.equal(win.level(), 0)
  assert.deepEqual(win.minimum, [800, 480])
})

test('refuses a zoom whose minimum size would not fit the display', () => {
  workArea = { x: 0, y: 0, width: 1280, height: 800 }
  const win = fakeWindow({ ...workArea })
  for (let i = 0; i < 10; i++) win.zoom('in')
  assert.equal(win.level(), 2.5)
  assert.ok(win.minimum[0] <= 1280 && win.minimum[1] <= 800)
})

test('moving to a shorter display limits zoom but allows zoom out and reset', () => {
  workArea = { x: 0, y: 0, width: 1920, height: 1080 }
  const win = fakeWindow({ ...workArea })
  for (let i = 0; i < 6; i++) win.zoom('in')
  workArea = { x: -1280, y: 32, width: 1280, height: 420 }
  win.emit('move')
  assert.equal(win.level(), 1)
  assert.deepEqual(win.bounds, workArea)
  assert.equal(win.minimum[0], 960)
  assert.ok(win.minimum[1] < 420)
  win.zoom('out')
  assert.equal(win.level(), 0.5)
  win.zoom('in')
  assert.equal(win.level(), 0.5)
  win.zoom('reset')
  assert.equal(win.level(), 0)
  assert.equal(win.minimum[0], 800)
  assert.ok(win.minimum[1] < 420)
  assert.deepEqual(win.bounds, workArea)
})

test('changes to the work area recover the title bar without undoing manual placement or size', () => {
  workArea = { x: 0, y: 0, width: 1920, height: 1080 }
  const win = fakeWindow({ x: 120, y: 0, width: 900, height: 520 })
  win.bounds.x = -20
  win.emit('move')
  assert.equal(win.bounds.x, -20)
  win.bounds.width = 2048
  win.emit('resize')
  win.emit('restore')
  assert.equal(win.bounds.width, 2048)
  win.bounds.width = 900
  workArea = { x: 0, y: 48, width: 1920, height: 1032 }
  screen.emit('display-metrics-changed')
  assert.deepEqual(win.bounds, { x: 0, y: 48, width: 900, height: 520 })
  win.emit('closed')
  workArea = { x: 0, y: 0, width: 800, height: 480 }
  screen.emit('display-removed')
  assert.equal(win.bounds.width, 900)
})

test('restoring a zoomed Wayland window keeps room for content below the title bar', () => {
  workArea = { x: 0, y: 0, width: 3840, height: 2160 }
  const win = fakeWindow({ ...workArea }, { wayland: true, maximized: true })
  for (let i = 0; i < 16; i++) win.zoom('in')
  assert.equal(win.level(), 8)
  win.maximized = false
  win.bounds = { x: 0, y: 0, width: 800, height: 480 }
  win.emit('unmaximize')
  assert.ok(win.bounds.height / win.webContents.getZoomFactor() >= 320)
  assert.ok(win.level() > 0)
})

test('native Wayland honors the tile instead of the monitor at (0, 0)', () => {
  workArea = { x: 0, y: 50, width: 1152, height: 600 }
  const tile = { x: 0, y: 0, width: 1440, height: 900 }
  const win = fakeWindow(tile, { wayland: true })
  win.zoom('in')
  assert.equal(win.level(), 0.5)
  assert.deepEqual(win.bounds, tile)
  assert.deepEqual(win.minimum, [800, 480])
  win.bounds = { x: 0, y: 0, width: 780, height: 460 }
  win.emit('resize')
  win.zoom('in')
  assert.equal(win.level(), 0.5)
  win.zoom('reset')
  assert.deepEqual(win.minimum, [780, 460])
  assert.deepEqual(win.bounds, { x: 0, y: 0, width: 780, height: 460 })
  win.bounds = tile
  win.emit('resize')
  assert.deepEqual(win.minimum, [800, 480])
})

test('Wayland size hints allow moving to a short display before the first resize', (t) => {
  workArea = { x: 0, y: 0, width: 1920, height: 1080 }
  const displays = [{ workArea }]
  t.mock.method(screen, 'getAllDisplays', () => displays)
  const win = fakeWindow({ ...workArea }, { wayland: true })
  win.zoom('in')
  displays.push({ workArea: { x: 1920, y: 0, width: 760, height: 420 } })
  screen.emit('display-added')
  assert.equal(win.minimum[0], 760)
  assert.ok(win.minimum[1] < 420)
  assert.equal(initialSize(true).minHeight, win.minimum[1])
  assert.equal(win.level(), 0.5)
  assert.deepEqual(win.bounds, workArea)
  displays.pop()
  screen.emit('display-removed')
  assert.deepEqual(win.minimum, [800, 480])
})

test('leaves a maximized window its size until restore', () => {
  workArea = { x: 0, y: 0, width: 1920, height: 1080 }
  const win = fakeWindow({ ...workArea }, { os: 'win32', maximized: true })
  win.zoom('in')
  workArea = { x: 0, y: 0, width: 1280, height: 720 }
  screen.emit('display-removed')
  assert.deepEqual(win.bounds, { x: 0, y: 0, width: 1920, height: 1080 })
  win.maximized = false
  win.emit('unmaximize')
  assert.deepEqual(win.bounds, workArea)
})

test('keeps the macOS traffic lights centred and clear of Home', () => {
  workArea = { x: 0, y: 25, width: 1920, height: 1055 }
  const win = fakeWindow({ x: 0, y: 25, width: 1280, height: 840 }, { os: 'darwin' })
  win.zoom('in')
  assert.deepEqual(win.buttons, { x: 12, y: Math.round((44 * 1.2 ** 0.5 - 12) / 2) })
  win.zoom('reset')
  assert.deepEqual(win.buttons, { x: 12, y: 16 })
  win.zoom('out')
  win.zoom('out')
  assert.equal(win.level(), -0.5)
})
