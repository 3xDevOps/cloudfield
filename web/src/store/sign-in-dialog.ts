import { create } from 'zustand'
import type { AgentLogin } from '@/lib/types'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

/**
 * What the sign-in dialog is open on: `first` signs an agent's default login in, `add` adds a Claude Code login,
 * `again` signs a login in again. `login` is the added login `again` replaces, or the running sign-in `add` returns to;
 * for that sign-in, `name`, `replaces` and `console` are what agent.login.list said of it, so they hold if it ends before the
 * dialog reads the list. `onAdded` hears of a login `add` added. `switching` signs in again a default login that is signed in,
 * from its own control: the dialog asks agent.login.check first. Nothing a person types is kept here, and nothing here is persisted.
 */
export type SignInTarget = {
  agent: string
  mode: 'first' | 'add' | 'again'
  switching?: boolean
  login?: string
  name?: string
  replaces?: string | null
  console?: boolean
  onAdded?: (login: AgentLogin) => void
}

/** Whether the gateway serves the terminal socket every sign-in runs on. */
export function useCanSignIn(): boolean {
  return useCapability().hasWS('terminal')
}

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
