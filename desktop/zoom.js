'use strict'

const { screen } = require('electron')

// The dashboard's desktop layout floor in CSS pixels. Electron reports
// window bounds and work areas in DIP, already accounting for display scale.
const MIN_WIDTH = 800
const MIN_HEIGHT = 480
// --top-bar-height in web/src/index.css.
const ROW_HEIGHT = 44
const LIGHT_HEIGHT = 12
const TRAFFIC_LIGHTS = { x: 12, y: (ROW_HEIGHT - LIGHT_HEIGHT) / 2 }
// Electron's own zoom step, as in its zoomIn and zoomOut menu roles.
const STEP = 0.5
// The navigation row reserves 80 CSS px for the traffic lights, which keep
// their native size; below 0.5 levels out (91%) Home runs into them.
const SMALLEST_DARWIN = -0.5
// Chromium stops shrinking the page at 25%.
const SMALLEST = Math.log(0.25) / Math.log(1.2)

// Leave at least one title row of vertical travel even on short screens.
function heightLimit(area) {
  return Math.max(0, area.height - ROW_HEIGHT)
}

// Wayland applies size hints before assigning a monitor or tile. A hint
// that only fits the current output can prevent moving to a smaller one.
function waylandLimits() {
  let width = MIN_WIDTH
  let height = MIN_HEIGHT
  for (const { workArea } of screen.getAllDisplays()) {
    width = Math.min(width, workArea.width)
    height = Math.min(height, heightLimit(workArea))
  }
  return { width, height }
}

function initialSize(wayland) {
  const { workArea } = screen.getPrimaryDisplay()
  const limits = wayland ? waylandLimits() : workArea
  return {
    width: Math.min(1280, workArea.width),
    height: Math.min(840, workArea.height),
    minWidth: Math.min(MIN_WIDTH, limits.width),
    minHeight: wayland ? limits.height : Math.min(MIN_HEIGHT, heightLimit(workArea)),
  }
}

// Native Wayland doesn't expose global window coordinates. Matching (0, 0)
// would use the wrong monitor; respect the compositor's actual allocation.
function manageWindow(target, wayland) {
  const contents = target.webContents
  let previousArea
  let buttonFactor = 1
  let limits = wayland && waylandLimits()

  function fit(step) {
    if (target.isDestroyed() || target.isMinimized()) return
    const bounds = target.getBounds()
    const area = wayland ? bounds : screen.getDisplayMatching(bounds).workArea
    const managed = wayland || target.isMaximized() || target.isFullScreen()
    const changed = !previousArea ||
      area.x !== previousArea.x || area.y !== previousArea.y ||
      area.width !== previousArea.width || area.height !== previousArea.height
    if (!managed) previousArea = area

    if (step) {
      const level = step === 'reset' ? 0 : contents.getZoomLevel() + (step === 'in' ? STEP : -STEP)
      if (level < (process.platform === 'darwin' ? SMALLEST_DARWIN : SMALLEST)) return
      // Never trap a user above 100% after moving to a smaller display.
      if (step === 'in') {
        const factor = 1.2 ** level
        const limit = managed ? bounds : area
        if (MIN_WIDTH * factor > limit.width || MIN_HEIGHT * factor > limit.height) return
      }
      contents.setZoomLevel(level)
    }

    // A compositor can restore a highly zoomed window into a small tile.
    // Keep at least a compact phone viewport without going below 100%.
    if (!step && contents.getZoomLevel() > 0) {
      const room = Math.max(1, Math.min(bounds.width, area.width, bounds.height, area.height) / 320)
      if (contents.getZoomFactor() > room) {
        contents.setZoomLevel(Math.floor(Math.log(room) / Math.log(1.2) / STEP) * STEP)
      }
    }
    const factor = contents.getZoomFactor()
    const minWidth = Math.min(Math.ceil(MIN_WIDTH * factor), wayland ? limits.width : area.width)
    const minHeight = Math.min(Math.ceil(MIN_HEIGHT * factor), wayland ? limits.height : heightLimit(area))
    // Respect smaller tiles and restored sizes. Only an explicit zoom in
    // or reset can grow the window, never moving or resizing it.
    const grow = !managed && (step === 'in' || step === 'reset')
    const floorWidth = grow ? minWidth : Math.min(minWidth, bounds.width)
    const floorHeight = grow ? minHeight : Math.min(minHeight, bounds.height)
    const [oldWidth, oldHeight] = target.getMinimumSize()
    if (oldWidth !== floorWidth || oldHeight !== floorHeight) target.setMinimumSize(floorWidth, floorHeight)

    // Don't snap back on every move or resize: a window can span monitors.
    if (!managed && (changed || bounds.width < floorWidth || bounds.height < floorHeight)) {
      const width = Math.min(area.width, Math.max(bounds.width, floorWidth))
      const height = Math.min(area.height, Math.max(bounds.height, floorHeight))
      const x = Math.max(area.x, Math.min(bounds.x, area.x + area.width - width))
      const y = Math.max(area.y, Math.min(bounds.y, area.y + area.height - height))
      if (x !== bounds.x || y !== bounds.y || width !== bounds.width || height !== bounds.height) {
        target.setBounds({ x, y, width, height })
      }
    }
    if (process.platform === 'darwin' && factor !== buttonFactor) {
      buttonFactor = factor
      target.setWindowButtonPosition({ x: TRAFFIC_LIGHTS.x, y: Math.round((ROW_HEIGHT * factor - LIGHT_HEIGHT) / 2) })
    }
  }

  const refresh = () => fit()
  target.on('resize', refresh)
  target.on('move', refresh)
  target.on('restore', refresh)
  target.on('unmaximize', refresh)
  target.on('leave-full-screen', refresh)
  contents.on('did-finish-load', refresh)
  const displayChanged = () => {
    if (wayland) limits = waylandLimits()
    refresh()
  }
  const events = ['display-added', 'display-removed', 'display-metrics-changed']
  for (const event of events) screen.on(event, displayChanged)
  target.once('closed', () => {
    for (const event of events) screen.removeListener(event, displayChanged)
  })
  refresh()
  return fit
}

module.exports = { TRAFFIC_LIGHTS, initialSize, manageWindow }
