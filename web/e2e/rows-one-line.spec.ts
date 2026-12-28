// No row of the dashboard wraps, overlaps or spills at the desktop widths a
// person uses with the sidebar open: a row's facts give way, its words fold to
// icons or counts and its actions keep their place instead
// (engineering/design-system/layout.md, Rows keep one line). The walk and its
// busy data are in rows-one-line.ts; the phone twin runs the same walk.

import { test } from './fixtures'
import { walkRows } from './rows-one-line'

test('no row breaks onto a second line at 1440, 1180, 1040 or 900px', async ({ page, cloudfield }) => {
  test.setTimeout(25 * 60 * 1000)
  await walkRows(page, cloudfield, [1440, 1180, 1040, 900], false)
})
