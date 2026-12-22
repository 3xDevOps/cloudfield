import { describe, expect, it } from 'vitest'
import { loginNameProblem, typedLoginName } from '@/lib/login-name'

describe('typedLoginName', () => {
  it.each([
    ['my work', 3, 'my-work', 3],
    ['teamMax', 5, 'teammax', 5],
    [' work', 1, 'work', 0],
    ['-my_work', 1, '-my_work', 1],
  ])('corrects %j with the caret at %i to %j with the caret at %i', (typed, at, name, caret) => {
    const field = document.createElement('input')
    field.value = typed
    field.setSelectionRange(at, at)
    expect(typedLoginName(field)).toBe(name)
    expect([field.value, field.selectionStart, field.selectionEnd]).toEqual([name, caret, caret])
  })
})

describe('loginNameProblem', () => {
  it('accepts what the server accepts', () => {
    for (const name of ['work', 'team-max', '9to5', 'a', 'a'.repeat(32), 'x-']) expect(loginNameProblem(name, [])).toBeNull()
  })

  it('waits for a first character', () => {
    expect(loginNameProblem('', [])).toBeNull()
  })

  it('refuses in the server\'s words', () => {
    expect(loginNameProblem('a'.repeat(33), [])).toBe('a login name has 1 to 32 characters')
    expect(loginNameProblem('default', [])).toBe('"default" names the login in your home; choose another name')
    expect(loginNameProblem('lgn-x', [])).toBe('a login name cannot start with "lgn-", which login ids do')
    expect(loginNameProblem('Work', [])).toBe(`login name "Work": use lowercase letters, digits and '-', starting with a letter or digit`)
    expect(loginNameProblem('-work', [])).toMatch(/starting with a letter or digit/)
    expect(loginNameProblem('team max', [])).toMatch(/use lowercase letters/)
    expect(loginNameProblem('my-work\u00a0', [])).toMatch(/use lowercase letters/)
  })

  it('refuses a name the member already has', () => {
    expect(loginNameProblem('work', ['default', 'work'])).toBe('you already have a login named "work"')
  })
})
