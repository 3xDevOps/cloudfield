import { render, screen } from '@testing-library/react'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'

test('the checked pill shows a check and an accent ring', () => {
  render(
    <RadioPills aria-label="Applies to" value="all">
      <RadioPillsItem value="all">All my workspaces</RadioPillsItem>
      <RadioPillsItem value="workspace">shop</RadioPillsItem>
    </RadioPills>,
  )
  const checked = screen.getByRole('radio', { name: 'All my workspaces' })
  const other = screen.getByRole('radio', { name: 'shop' })
  expect(checked.querySelector('svg')).not.toBeNull()
  expect(other.querySelector('svg')).toBeNull()
  expect(checked.className).toContain('data-[state=checked]:ring-accent')
})
