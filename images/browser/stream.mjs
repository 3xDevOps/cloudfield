import { limits, requireValue, screencast } from './session.mjs';

// Wire record: uint32be JSON length, uint32be image length, JSON metadata, JPEG.
// Each viewer retains at most one pending record, replaced by the newest frame.
export function encodeFrame(metadata, bytes) {
  const header = Buffer.from(JSON.stringify(metadata));
  requireValue(header.length <= 16384 && bytes.length > 0 && bytes.length <= limits.frame, 'Frame exceeds transport limit', 'resource_limit');
  const prefix = Buffer.allocUnsafe(8);
  prefix.writeUInt32BE(header.length, 0);
  prefix.writeUInt32BE(bytes.length, 4);
  return Buffer.concat([prefix, header, bytes]);
}

// Small frames flow at up to 20 a second; large ones slow toward the budget, never below 10 a second.
export const frameGap = (bytes) => Math.min(100, Math.max(50, bytes * 1000 / limits.viewerBytesPerSecond));

export async function streamPage(session, request, response) {
  const state = session.target(request);
  requireValue(state.streams.size < 4, 'Maximum browser viewers reached', 'resource_limit');
  const cdp = await session.cdp(state);
  requireValue(!response.destroyed, 'Browser viewer disconnected', 'cancelled');
  // Getting the CDP session can yield to navigation; never attach to a stale page.
  session.target(request);
  if (state.screencastStop) await state.screencastStop;
  session.target(request);
  requireValue(!response.destroyed, 'Browser viewer disconnected', 'cancelled');
  requireValue(state.streams.size < 4, 'Maximum browser viewers reached', 'resource_limit');
  let latest = null;
  let blocked = false;
  let ended = false;
  let ready = false;
  let lastSent = 0;
  let lastBytes = 0;
  state.frameSequence ||= 0;
  let timer;
  const flush = () => {
    if (ended || !ready || blocked || !latest) return;
    const wait = lastSent + frameGap(lastBytes) - Date.now();
    if (wait > 0) { timer ??= setTimeout(() => { timer = undefined; flush(); }, wait); return; }
    const frame = latest;
    latest = null;
    blocked = !response.write(frame);
    lastSent = Date.now();
    lastBytes = frame.length;
  };
  const drained = () => { blocked = false; flush(); };
  const cleanup = () => {
    if (ended) return;
    ended = true;
    latest = null;
    clearTimeout(timer);
    response.off('drain', drained);
    state.streams.delete(viewer);
    if (!state.streams.size) {
      for (const ack of state.acks) clearTimeout(ack);
      clearTimeout(state.refreshTimer);
      state.latestFrame = null;
      cdp.off('Page.screencastFrame', state.frameListener);
      state.screencastStop = cdp.send('Page.stopScreencast').catch(() => {});
    }
  };
  const viewer = {
    end: () => { cleanup(); response.end(); },
    invalidate: () => { latest = null; },
    frame: (frame) => { latest = frame; flush(); },
  };
  const first = state.streams.size === 0;
  state.streams.add(viewer);
  response.once('close', cleanup);
  response.on('drain', drained);
  try {
    if (first) {
      Object.assign(state, { acks: new Set(), nextAck: 0, paced: false, shrunk: false });
      state.frameListener = (event) => {
        // Chromium encodes nothing while three frames are unacknowledged, so
        // spacing acknowledgements paces it to 20 frames a second, never waiting on viewers.
        const wait = Math.max(0, state.nextAck - Date.now());
        state.nextAck = Date.now() + wait + 50;
        state.paced ||= wait > 0;
        clearTimeout(state.refreshTimer);
        const ack = setTimeout(() => {
          state.acks.delete(ack);
          void cdp.send('Page.screencastFrameAck', { sessionId: event.sessionId }).catch(() => {});
          // A skipped frame can hold a burst's last change, which Chromium never sends again.
          if (state.paced && !state.acks.size) state.refreshTimer = setTimeout(() => { state.paced = false; void session.restartScreencast(state).catch(() => {}); }, 100);
        }, wait);
        state.acks.add(ack);
        if (!Number.isFinite(event.metadata.timestamp) || event.metadata.timestamp <= state.viewportChanged) return;
        const size = state.page.viewportSize();
        if (event.metadata.deviceWidth !== size.width || event.metadata.deviceHeight !== size.height) return;
        if (Buffer.byteLength(event.data, 'base64') > limits.frame) {
          // Every gateway and dashboard version refuses a larger frame, so send page-size pixels instead.
          if (!state.shrunk) { state.shrunk = true; void session.restartScreencast(state).catch(() => {}); }
          return;
        }
        const bytes = Buffer.from(event.data, 'base64');
        if (!bytes.length || bytes.length > limits.frame) return;
        // Cache the complete immutable record, not pixels that a late viewer
        // could accidentally label with a newer revision or capture time.
        state.latestFrame = encodeFrame({ session_id: session.sessionID, page_id: state.id, page_revision: state.revision, viewport_id: state.viewportID, ...size, content_type: 'image/jpeg', captured_at: new Date(event.metadata.timestamp * 1000).toISOString(), sequence: ++state.frameSequence, offset_top: event.metadata.offsetTop, page_scale_factor: event.metadata.pageScaleFactor, scroll_x: event.metadata.scrollOffsetX, scroll_y: event.metadata.scrollOffsetY }, bytes);
        for (const stream of state.streams) stream.frame(state.latestFrame);
      };
      cdp.on('Page.screencastFrame', state.frameListener);
      await cdp.send('Page.startScreencast', screencast);
    }
    if (state.latestFrame) viewer.frame(state.latestFrame);
    if (ended) return;
    response.writeHead(200, { 'Content-Type': 'application/x-cloudfield-browser-frames', 'Cache-Control': 'no-store' });
    response.flushHeaders();
    ready = true;
    flush();
  } catch (error) { cleanup(); throw error; }
}
