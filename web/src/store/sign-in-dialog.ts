import { create } from 'zustand'
import { useStore } from '@/store'

/**
 * What the sign-in dialog is open on: `first` signs an agent's default login in, `add` adds a Claude Code login,
 * `again` signs a login in again. `login` is the added login `again` replaces, or the running sign-in `add` returns to.
 * Nothing a person types is kept here, and nothing here is persisted.
 */
export type SignInTarget = { agent: string; mode: 'first' | 'add' | 'again'; login?: string; name?: string }

export const useSignInDialog = create<{ target: SignInTarget | null }>(() => ({ target: null }))

export function openSignIn(target: SignInTarget) {
  useSignInDialog.setState({ target })
}

export function closeSignIn() {
  useSignInDialog.setState({ target: null })
}

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) closeSignIn()
})
