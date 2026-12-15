import { render, screen } from '@testing-library/react'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'

describe('RadioPills', () => {
  it('the checked pill shows a check and an accent ring', () => {
    render(
      <RadioPills aria-label="Show" value="changes">
        <RadioPillsItem value="changes">Changes</RadioPillsItem>
        <RadioPillsItem value="whole">Whole text</RadioPillsItem>
      </RadioPills>,
    )
    const checked = screen.getByRole('radio', { name: 'Changes' })
    expect(checked.className).toContain('data-[state=checked]:ring-accent')
    expect(checked.getAttribute('data-state')).toBe('checked')
    for (const pill of screen.getAllByRole('radio')) {
      const check = pill.querySelector('[data-slot=radio-pills-check]')!
      expect(check.getAttribute('class')).toContain('in-data-[state=checked]:block')
      expect(check.getAttribute('aria-hidden')).toBe('true')
    }
  })
})
