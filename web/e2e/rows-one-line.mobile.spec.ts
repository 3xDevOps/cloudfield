// The phone twin of rows-one-line.spec.ts: the same walk at 412 and 360px.

import { test } from './mobile'
import { walkRows } from './rows-one-line'

test('no row breaks onto a second line on a 412 or 360px phone', async ({ page, cloudfield }) => {
  test.setTimeout(20 * 60 * 1000)
  await walkRows(page, cloudfield, [412, 360], true)
})
