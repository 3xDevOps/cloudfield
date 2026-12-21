// The view controls of a desktop session: the main view is picked from the
// chat card's Main view tab, and the panels beside it from the toolbar's panel
// bar. A phone keeps its row of view tabs and does not use this.

import { expect, type Locator, type Page } from '@playwright/test'

/** A desktop session's views within `scope`: the page, or one tile where several show sessions. */
export class SessionViews {
  private readonly page: Page

  constructor(private readonly scope: Page | Locator) {
    this.page = 'page' in scope ? scope.page() : scope
  }

  /** The chat card's tab list that picks the main view. */
  get tabs(): Locator {
    return this.scope.getByRole('tablist', { name: 'Main view' })
  }

  /** The Main view tab's part for `name`; a view another tile shows adds where to its name. */
  tab(name: string): Locator {
    return this.tabs.getByRole('tab', { name: new RegExp(`^${name}(,|$)`) })
  }

  /** The panel bar's chip for a panel that opens beside the chat. */
  toggle(name: string): Locator {
    return this.scope.getByRole('group', { name: 'Panels' }).getByRole('button', { name, exact: true })
  }

  /** An open panel. Chat's own changes bar is a region named Changes too, so the panel is the one that closes. */
  panel(name: string): Locator {
    return this.scope.getByRole('region', { name, exact: true }).filter({ has: this.page.getByRole('button', { name: `Close ${name}`, exact: true }) })
  }

  /** Puts `name` on screen as a person would: its chip if it has one, else its part of the Main view tab. */
  async show(name: string): Promise<void> {
    // Every session has a Changes switch; once it is up, the header knows whether Terminal is a panel, as it is only beside an Enhanced session's Chat.
    await expect(this.toggle('Changes')).toBeVisible()
    const toggle = this.toggle(name)
    if (await toggle.count()) {
      if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click()
      await expect(toggle).toHaveAttribute('aria-pressed', 'true')
      return
    }
    const tab = this.tab(name)
    if ((await tab.getAttribute('aria-selected')) !== 'true') await tab.click()
    await expect(tab).toHaveAttribute('aria-selected', 'true')
  }

  async hide(name: string): Promise<void> {
    const toggle = this.toggle(name)
    await expect(toggle).toHaveAttribute('aria-pressed', 'true')
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-pressed', 'false')
  }

  /** Asserts the main view, and that exactly `panels` of its views are open beside it; Details is not a view and is left out. */
  async expectShown(main: string, ...panels: string[]): Promise<void> {
    await expect(this.tab(main)).toHaveAttribute('aria-selected', 'true')
    for (const name of panels) await expect(this.toggle(name)).toHaveAttribute('aria-pressed', 'true')
    await expect(this.scope.locator('[role=group][aria-label=Panels] button[aria-pressed=true]:not([data-panel=details])')).toHaveCount(panels.length)
  }
}
