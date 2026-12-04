import { describe, expect, it } from 'vitest'
import { loginNameProblem } from '@/lib/login-name'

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
  })

  it('refuses a name the member already has', () => {
    expect(loginNameProblem('work', ['default', 'work'])).toBe('you already have a login named "work"')
  })
})
