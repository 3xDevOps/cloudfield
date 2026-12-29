// A server that fails while admitting this computer's device, on a store
// error of its own, did not refuse the device key. The full-window page says
// so and offers a retry, which admits a join the server already accepted.

import { expect, test } from './fixtures'

test('a failed admission reads as a server error to retry, not a refused key', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const banner =
    "the server failed while admitting this device. Connect again; if it fails again, an admin finds the reason in the server log: sudo journalctl -u cloudfield-server | grep 'sshd: edge admission failed'"
  await page.routeWebSocket(/\/ws\/events/, (ws) => void ws.close({ code: 1011 }))
  await page.route(/\/api\/(?!local)/, (route) =>
    route.fulfill({
      status: 503,
      json: {
        error: {
          code: -32004,
          message: `server unreachable: ${banner}`,
          data: { refusal: { kind: 'admit-failed', refusal: banner } },
        },
      },
    }),
  )

  await page.goto(alice.url)

  const heading = page.getByRole('heading', { name: 'Your server failed while admitting this computer' })
  await expect(heading).toBeVisible()
  const alert = page.getByRole('alert').filter({ has: heading })
  await expect(alert).toContainText('nothing was refused')
  await expect(alert).toContainText('ask an admin of the server to run the log command under Technical details')
  await expect(alert).not.toContainText("refused this computer's device key")
  await expect(alert.getByRole('button', { name: 'Retry connection' })).toBeVisible()
})
