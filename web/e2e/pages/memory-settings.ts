// Settings → Memory with the server's `assistant-memory` feature on, as the
// page object the memory specs drive. Every locator starts from a role and
// name the page gives a person or a screen reader.

import { expect, type Locator, type Page } from '@playwright/test'

/** The server flag that announces `assistant-memory`. */
export const assistantMemoryServer = { args: ['--assistant-memory'] }

/** An entry's file name without its folder and `.md`, as its row names it. */
export const entryName = (path: string) => path.replace(/^.*\//, '').replace(/\.md$/, '')

/** The open entry: its heading, header caption, body and share control. */
class EntryDocument {
  constructor(private readonly page: Page) {}

  get article(): Locator {
    return this.page.locator('article[aria-label]').last()
  }

  heading(path: string): Locator {
    return this.page.getByRole('heading', { name: path, exact: true })
  }

  get editor(): Locator {
    return this.page.getByRole('textbox', { name: 'Body', exact: true })
  }

  async edit(body: string): Promise<void> {
    await this.page.getByRole('button', { name: 'Edit', exact: true }).click()
    await this.editor.fill(body)
    await this.page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(this.editor).toBeHidden()
  }
}

/** Edit, History and Forget: a row under the heading on a desktop, a bottom toolbar on a phone. */
class EntryActions {
  constructor(private readonly page: Page) {}

  /** The phone's bottom bar. */
  get bar(): Locator {
    return this.page.getByRole('toolbar', { name: 'Entry actions' })
  }

  get edit(): Locator {
    return this.page.getByRole('button', { name: 'Edit', exact: true })
  }

  history(versions: number): Locator {
    return this.page.getByRole('button', { name: `History, ${versions} versions`, exact: true })
  }

  forget(path: string): Locator {
    return this.page.getByRole('button', { name: `Forget ${path}`, exact: true })
  }
}

class EntryHistory {
  constructor(private readonly page: Page) {}

  get section(): Locator {
    return this.page.getByRole('region', { name: 'History', exact: true })
  }

  versions(count: number): Locator {
    return this.section.getByRole('list', { name: `History, ${count} versions` })
  }

  title(): Locator {
    return this.section.getByRole('heading', { level: 3 })
  }
}

/** The Forget confirmation: a dialog on a desktop, a bottom sheet on a phone. */
class ForgetSheet {
  constructor(private readonly page: Page) {}

  dialog(path: string): Locator {
    return this.page.getByRole('alertdialog', { name: `Forget ${path}?` })
  }

  cancel(path: string): Locator {
    return this.dialog(path).getByRole('button', { name: 'Cancel', exact: true })
  }

  confirm(path: string): Locator {
    return this.dialog(path).getByRole('button', { name: 'Forget for good', exact: true })
  }

  async forget(path: string): Promise<void> {
    await expect(this.dialog(path)).toContainText('What goes')
    await this.confirm(path).click()
    await expect(this.dialog(path)).toBeHidden()
  }
}

class MemorySearch {
  constructor(private readonly page: Page) {}

  get box(): Locator {
    return this.page.getByRole('searchbox', { name: 'Search memory, the log and earlier conversations' })
  }

  get results(): Locator {
    return this.page.getByRole('region', { name: 'Search results' })
  }

  async find(query: string): Promise<void> {
    await this.box.fill(query)
    await expect(this.results.getByRole('status')).not.toHaveText('')
  }
}

class EntryList {
  constructor(
    private readonly page: Page,
    private readonly name: string,
  ) {}

  get list(): Locator {
    return this.page.getByRole('list', { name: this.name, exact: true })
  }

  get heading(): Locator {
    return this.page.locator('[data-list-heading]')
  }
}

export class MemorySettings {
  readonly document: EntryDocument
  readonly actions: EntryActions
  readonly history: EntryHistory
  readonly forgetSheet: ForgetSheet
  readonly search: MemorySearch
  readonly quarantined: EntryList
  readonly review: EntryList

  constructor(readonly page: Page) {
    this.document = new EntryDocument(page)
    this.actions = new EntryActions(page)
    this.history = new EntryHistory(page)
    this.forgetSheet = new ForgetSheet(page)
    this.search = new MemorySearch(page)
    this.quarantined = new EntryList(page, 'Quarantined')
    this.review = new EntryList(page, 'Keep or remove')
  }

  /**
   * Opens Settings → Memory on the member's tokened URL, at `entry` when
   * given: a folder such as `procedures/`, or an entry's path.
   */
  static async open(page: Page, url: string, entry?: string): Promise<MemorySettings> {
    const address = new URL(url)
    address.searchParams.set('page', 'settings')
    address.searchParams.set('id', 'memory')
    if (entry) address.searchParams.set('entry', entry)
    await page.goto(address.toString())
    // A phone shows the privacy line only on the folder list; a deep link lands below it.
    if (!entry) await expect(page.getByText('Assistant memory · only you can read it.')).toBeVisible()
    return new MemorySettings(page)
  }

  /** A folder's row, named "Procedures, 3 entries" with ", read-only" on a read-only folder. */
  folder(label: string): Locator {
    return this.page.getByRole('button', { name: new RegExp(`^${label}, \\d+ (entry|entries)`) })
  }

  /** The folder's entry list. */
  entries(label: string): Locator {
    return this.page.getByRole('list', { name: label, exact: true })
  }

  /** An entry's row in the open list. */
  entry(path: string): Locator {
    return this.page.getByRole('button', { name: new RegExp(`^${entryName(path)},`) })
  }

  /** The phone's back button above a document or list. */
  back(label: string): Locator {
    return this.page.getByRole('button', { name: label, exact: true })
  }
}
