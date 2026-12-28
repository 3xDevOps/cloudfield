// The same hold on a phone: Settings → Connections shows no Reconnect or Move
// until the signed-in identity is known, so a tap cannot land on a button
// that hydration remounts.

import { openConnectorsDialogsAfterLoad } from './connectors-load'
import { test } from './mobile'

test('Settings waits for the signed-in identity, then Reconnect and Move dialogs stay open', async ({ page, cloudfield }) => {
  await openConnectorsDialogsAfterLoad(page, cloudfield)
})

test('Settings keeps waiting while a saved state of another member is on screen', async ({ page, cloudfield }) => {
  await openConnectorsDialogsAfterLoad(page, cloudfield, { saved: true })
})
