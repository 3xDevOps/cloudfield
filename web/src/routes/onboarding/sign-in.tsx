import { useEffect, useState } from 'react'
import { ArrowLeft } from '@/components/icons'
import { UpdateNotice } from '@/components/shell/sidebar-footer'
import { desktopBridge, WindowControls } from '@/components/shell/window-bar'
import { Button } from '@/components/ui/button'
import { UpdateCenter } from '@/components/update-banner'
import { api, type Api } from '@/lib/api'
import { parseClaim, parseJoin } from '@/lib/claim-link'
import { shellQuote } from '@/lib/shell'
import { forgetHandedLink, handedLink, onHandedLink } from '@/lib/url-state'
import { cn } from '@/lib/utils'
import { EdgeSignIn, ErrorLine, LinkByCommand } from '@/routes/onboarding/edge-link'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

/** The launch splash's lockup lands on this box, so it keeps the logo file's own proportions. */
function Logo() {
  return (
    <div data-splash-target className="aspect-[1014/200] w-[200px] shrink-0">
      <img src="/cloudfield-logo-small.svg" alt="Cloudfield" className="hidden size-full dark:block" />
      <span
        role="img"
        aria-label="Cloudfield"
        className="block size-full bg-text dark:hidden"
        style={{ mask: 'url(/cloudfield-logo-small.svg) center / contain no-repeat' }}
      />
    </div>
  )
}

function opened() {
  forgetHandedLink()
  const store = useStore.getState()
  store.setOnboardingStep('Repository')
  store.navigate('onboarding')
  store.reconnect()
}

/**
 * The first screen: sign in with GitHub, then open a server the account
 * reaches. It fills the window, with no app chrome around it. "Link another
 * server" and a link handed over by the OS open the same screen.
 */
export function SignInScreen({ client = api }: { client?: Api }) {
  const caps = useCapability()
  // Until the gateway says what it serves, a handed link has no way to go yet.
  const known = useStore((s) => s.capabilities !== null)
  const linkStatus = useStore((s) => s.linkStatus)
  const [link, setLink] = useState(handedLink)
  useEffect(() => onHandedLink(setLink), [])
  const desktop = desktopBridge()
  const linked = linkStatus?.server_configured === true
  const leave = () => {
    forgetHandedLink()
    useStore.getState().navigate('board')
  }

  // A link made from a terminal while this screen is open reaches no stream,
  // so coming back to the window asks the gateway again.
  const readsLink = !linked && caps.hasLocal('link.status')
  useEffect(() => {
    if (!readsLink) return
    const check = () =>
      client.localLinkStatus().then((status) => {
        if (!status.server_configured) return
        useStore.getState().setLinkStatus(status)
        opened()
      }, () => {})
    window.addEventListener('focus', check)
    return () => window.removeEventListener('focus', check)
  }, [client, readsLink])

  const claim = link?.kind === 'claim' ? parseClaim(link.link) : null
  let body
  if (!known) {
    body = null
  } else if (link && !(link.kind === 'join' ? parseJoin(link.link) : claim)) {
    body = <ErrorLine>{`${link.link} is not a ${link.kind} link`}</ErrorLine>
  } else if (link && !caps.hasLocal(`edge.${link.kind}`)) {
    body = (
      <LinkByCommand
        link={link.link}
        command={claim
          ? `aether link --claim ${shellQuote(claim.code)}${claim.edge ? ` --edge ${shellQuote(claim.edge)}` : ''}`
          : `aether link ${shellQuote(link.link)}`}
      />
    )
  } else {
    body = (
      <EdgeSignIn
        client={client}
        link={link}
        current={linked && linkStatus?.edge_url && linkStatus.server_id ? { edge: linkStatus.edge_url, server: linkStatus.server_id, open: leave } : undefined}
        onLink={setLink}
        onLinked={opened}
      />
    )
  }

  return (
    <div className="flex h-full min-h-0 flex-col bg-canvas text-ui text-text">
      {(desktop || linked) && (
        <div
          className={cn(
            'flex min-h-10 shrink-0 items-center px-2 pt-[var(--safe-top)] coarse:min-h-12',
            desktop && 'select-none [-webkit-app-region:drag] [&_button]:[-webkit-app-region:no-drag]',
            desktop?.platform === 'darwin' && 'pl-20',
          )}
        >
          {linked && (
            <Button variant="ghost" onClick={leave}>
              <ArrowLeft aria-hidden />
              Back
            </Button>
          )}
          <span className="flex-1" />
          <WindowControls />
        </div>
      )}
      <main className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-md flex-col items-center px-6 pt-[12vh] pb-16 sm:pt-[20vh]">
          <Logo />
          <div className="mt-10 flex w-full flex-col items-center">{body}</div>
        </div>
      </main>
      <div className="flex shrink-0 justify-center pb-[calc(0.5rem+env(safe-area-inset-bottom))]">
        <UpdateNotice />
      </div>
      <UpdateCenter client={client} />
    </div>
  )
}
