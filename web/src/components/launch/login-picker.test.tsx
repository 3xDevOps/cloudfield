import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { LoginPicker } from '@/components/launch/login-picker'
import { pickOption } from '@/test/select'

const logins = [{ id: 'default', name: 'default', kind: 'subscription' as const, automatic: true, shared: true, position: 0 }]

describe('the Login field of New session', () => {
  it('runs Add a login… only from the open list, never from a key typed on the closed field', async () => {
    const onAdd = vi.fn()
    const onChange = vi.fn()
    render(<LoginPicker logins={logins} value="" onChange={onChange} onAdd={onAdd} now={0} moves />)
    const field = screen.getByRole('combobox', { name: 'Login' })

    field.focus()
    await userEvent.keyboard('aa')
    expect(onAdd).not.toHaveBeenCalled()
    expect(field.textContent).toBe('Automatic')

    await pickOption(field, 'Add a login…')
    expect(onAdd).toHaveBeenCalledTimes(1)
    expect(onChange).not.toHaveBeenCalled()
  })
})
