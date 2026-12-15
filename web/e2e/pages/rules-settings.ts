// Settings → Rules: the member's own rules in their words, grouped as
// Enforced, Judged, Lapsed and Off, with Add a rule, the over-budget banner
// and a rule's detail.

import type { Locator, Page } from '@playwright/test'

export class RulesSettings {
  constructor(private readonly page: Page) {}

  async open(): Promise<void> {
    await this.page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'Settings', exact: true }).click()
    await this.page.getByRole('navigation', { name: 'Settings' }).getByRole('button', { name: 'Rules', exact: true }).click()
  }

  /** A group by its heading: Enforced, Judged, Lapsed, Off or Always comes to you. */
  group(name: string): Locator {
    return this.page.getByRole('region', { name: new RegExp(`^${name}(,|$)`) })
  }

  /** A rule's row, found by its words. */
  rule(words: string): Locator {
    return this.page.getByRole('listitem').filter({ has: this.page.getByText(`“${words}”`, { exact: true }) })
  }

  /** A kept restriction's row, found by the server's sentence. */
  hold(sentence: string): Locator {
    return this.page.getByRole('listitem').filter({ hasText: 'Restriction kept · Review or lift' }).filter({ hasText: sentence })
  }

  /** The rule's On/Off switch, named by its words. */
  toggle(words: string): Locator {
    return this.page.getByRole('switch', { name: `“${words}”` })
  }

  /** Add a rule: the form on a desktop, the docked button and its sheet on a phone. */
  get add(): Locator {
    return this.page.locator('#rule-add')
  }

  get addSheet(): Locator {
    return this.page.getByRole('dialog', { name: 'Add a rule' })
  }

  get banner(): Locator {
    return this.page.getByText('Your rules are longer than your Assistant always reads')
  }

  /** A rule's detail and History: a side sheet on a desktop, a pushed screen on a phone. */
  get detail(): Locator {
    return this.page.getByRole('dialog', { name: 'History' })
  }
}
