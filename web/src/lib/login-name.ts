/** The longest login name the server keeps (domain.MaxLoginNameLen). */
export const maxLoginNameLength = 32

const corrected = (typed: string) => typed.replace(/^ +/, '').replaceAll(' ', '-').replace(/[A-Z]/g, (letter) => letter.toLowerCase())

/**
 * The login name typed in `field`, with spaces and capitals corrected. It corrects the field itself, because the browser
 * moves the caret to the end when React writes a value that differs from the typed one.
 */
export function typedLoginName(field: HTMLInputElement): string {
  const name = corrected(field.value)
  if (name !== field.value) {
    const caret = corrected(field.value.slice(0, field.selectionStart ?? undefined)).length
    field.value = name
    field.setSelectionRange(caret, caret)
  }
  return name
}

/**
 * Why the server would refuse `name` for a new login, in its own words (domain.ValidateLoginName and the name check of
 * agent.login.add), or null. An empty name is not yet a refusal; `taken` are the names of the member's logins.
 */
export function loginNameProblem(name: string, taken: string[]): string | null {
  if (name === '') return null
  if (name.length > maxLoginNameLength) return `a login name has 1 to ${maxLoginNameLength} characters`
  if (name === 'default') return '"default" names the login in your home; choose another name'
  if (name.startsWith('lgn-')) return 'a login name cannot start with "lgn-", which login ids do'
  if (!/^[a-z0-9][a-z0-9-]*$/.test(name)) return `login name "${name}": use lowercase letters, digits and '-', starting with a letter or digit`
  if (taken.includes(name)) return `you already have a login named "${name}"`
  return null
}
