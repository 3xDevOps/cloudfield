/** jsdom fetches no picture, so give each one this natural size and let it load. */
export function loadPictures(width = 1280, height = 800) {
  vi.stubGlobal('Image', class {
    onload?: () => void
    naturalWidth = width
    naturalHeight = height
    set src(_: string) {
      queueMicrotask(() => this.onload?.())
    }
  })
}
