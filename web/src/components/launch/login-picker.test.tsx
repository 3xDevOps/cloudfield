import { act, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { LoginPicker } from '@/components/launch/login-picker'
import { stationFold } from '@/components/launch/station-fold'
import { pickOption } from '@/test/select'

const logins = [{ id: 'default', name: 'default', kind: 'subscription' as const, automatic: true, shared: true, position: 0 }]

describe('the Login field of New session', () => {
  it('runs Add a login… only from the open list, never from a key typed on the closed field', async () => {
    const onAdd = vi.fn()
    const onChange = vi.fn()
    render(<LoginPicker logins={logins} value="" onChange={onChange} onAdd={onAdd} now={0} />)
    const field = screen.getByRole('combobox', { name: 'Login' })

    field.focus()
    await userEvent.keyboard('aa')
    expect(onAdd).not.toHaveBeenCalled()
    expect(field.textContent).toBe('Automatic')

    await pickOption(field, 'Add a login…')
    expect(onAdd).toHaveBeenCalledTimes(1)
    expect(onChange).not.toHaveBeenCalled()
  })

  it('folds to its key where the line is short, keeping the login in its name and its tooltip', async () => {
    render(<LoginPicker logins={logins} value="default" onChange={() => {}} now={0} />)
    const field = screen.getByRole('combobox', { name: 'Login' })
    expect(field.textContent).toBe('default')
    // The value and the chevron share the fold, so only the key is left; the value stays the field's text.
    const value = field.querySelector('[data-slot=select-value]')!
    expect(value.parentElement!.className).toBe(stationFold.login)
    expect(field.querySelector('.lucide-chevron-down')!.getAttribute('class')).toContain(stationFold.login)
    fireEvent.keyDown(document.body, { key: 'Tab' })
    act(() => field.focus())
    expect((await screen.findByRole('tooltip')).textContent).toBe('Login: default')
  })
})
