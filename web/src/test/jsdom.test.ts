// xterm leaves its <style> inside the host a test unmounts. A jsdom that kept
// such a sheet listed made every later computed-style read in the file match
// its rules too, and the only symptom was a slower run.
it('drops the stylesheet of a <style> whose parent is removed', () => {
  const before = document.styleSheets.length
  const wrapper = document.createElement('div')
  const style = document.createElement('style')
  style.textContent = '.jsdom-orphan {}'
  wrapper.append(style)
  document.body.append(wrapper)
  expect(document.styleSheets).toHaveLength(before + 1)

  wrapper.remove()

  expect(document.styleSheets).toHaveLength(before)
})
