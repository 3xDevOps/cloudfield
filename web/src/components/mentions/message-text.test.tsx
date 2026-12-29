import { act, fireEvent, render } from '@testing-library/react'
import { MessageText } from '@/components/mentions/message-text'
import { api } from '@/lib/api'
import { useAttention } from '@/routes/needs-you/attention'
import { alice, attentionMention } from '@/test/fixtures'

const seen = vi.spyOn(api, 'runRoomMentionSeen')
/** What a point of the page shows; jsdom has no layout. */
let onTop: Element | null = null

function draw(...ids: string[]) {
  const { container } = render(<>{ids.map((id) => <p key={id}><MessageText id={id} body="Alice look" mentions={[{ member_id: alice.id, start: 0, length: 5 }]} /></p>)}</>)
  return container
}

beforeEach(() => {
  onTop = null
  document.elementFromPoint = () => onTop
  seen.mockReset().mockResolvedValue({})
  useAttention.setState({ mentions: ['m1', 'm2'].map((message_id) => attentionMention({ message_id })), seen: new Set(), mentionErrors: {} })
})

describe('MessageText', () => {
  it('marks a mention seen once it shows and the person acts, never by being drawn', () => {
    const row = draw('m1', 'other').querySelector('p')
    fireEvent.keyDown(window)
    expect(seen).not.toHaveBeenCalled()
    onTop = row
    expect(seen).not.toHaveBeenCalled()
    fireEvent.wheel(window)
    expect(seen).toHaveBeenCalledExactlyOnceWith({ message_ids: ['m1'] })
    fireEvent.wheel(window)
    expect(seen).toHaveBeenCalledTimes(1)
  })

  it('counts a pointer that moves, not one that rests while the page changes under it', () => {
    onTop = draw('m1').querySelector('p')
    fireEvent.pointerMove(window, { clientX: 5, clientY: 5 })
    fireEvent.pointerMove(window, { clientX: 5, clientY: 5 })
    expect(seen).not.toHaveBeenCalled()
    fireEvent.pointerMove(window, { clientX: 6, clientY: 5 })
    expect(seen).toHaveBeenCalledTimes(1)
  })

  it('marks every one on screen in one call, a message drawn twice once', () => {
    const container = draw('m1', 'm2')
    const rail = draw('m1')
    document.elementFromPoint = vi.fn().mockReturnValueOnce(container.children[0]).mockReturnValueOnce(container.children[1]).mockReturnValue(rail.children[0])
    fireEvent.keyDown(window)
    expect(seen).toHaveBeenCalledExactlyOnceWith({ message_ids: ['m1', 'm2'] })
  })

  it('does not ask again for one the server refused', async () => {
    seen.mockRejectedValue(new Error('refused'))
    onTop = draw('m1').querySelector('p')
    await act(async () => void fireEvent.keyDown(window))
    expect(useAttention.getState().mentionErrors).toEqual({ m1: 'refused' })
    fireEvent.keyDown(window)
    expect(seen).toHaveBeenCalledTimes(1)
  })
})
