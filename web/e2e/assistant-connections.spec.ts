import { openConnections } from './assistant-connections'
import { expect, test } from './fixtures'
import { join, signInAdmin } from './harness/setup'

test('members connect independently and a super admin classifies a tool by revision', async ({ page, context, cloudfield }) => {
  const admin = await cloudfield.member('lee')
  const reader = await cloudfield.member('sam')
  await signInAdmin(admin, cloudfield.server)
  await join(admin, reader, cloudfield.server)
  const decision = await openConnections(page, admin, true)
  const personal = await openConnections(await context.newPage(), reader, false)
  await expect(personal.getByText('Request review')).toBeVisible()
  await expect(personal.getByText('Save review')).toHaveCount(0)
  for (const choice of ['Read', 'Write']) {
    await decision.getByLabel('Classification').selectOption({ label: choice })
    await decision.getByText('Save review').click()
    await expect(decision.getByRole('heading', { name: `find_book ${choice}` })).toBeVisible()
  }
})
