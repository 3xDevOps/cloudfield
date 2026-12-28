import { test } from './fixtures'

test('a tab closing as the test ends does not fail it', async ({ page, context, browser, cloudfield }) => {
  void cloudfield
  await page.goto('about:blank')
  const tabs = await Promise.all(Array.from({ length: 24 }, () => context.newPage()))
  const other = await browser.newContext()
  tabs.forEach((tab, i) => setTimeout(() => void tab.close(), 1 + (i % 6)))
  setTimeout(() => void other.close(), 3)
})
