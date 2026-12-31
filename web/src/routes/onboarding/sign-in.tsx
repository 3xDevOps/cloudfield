import { useEffect, useState } from 'react'
import { ArrowLeft } from '@/components/icons'
import { UpdateNotice } from '@/components/shell/sidebar-footer'
import { OutsideFrame } from '@/components/shell/outside-frame'
import { Button } from '@/components/ui/button'
import { UpdateCenter } from '@/components/update-banner'
import { api, type Api } from '@/lib/api'
import { parseClaim, parseJoin } from '@/lib/claim-link'
import { shellQuote } from '@/lib/shell'
import { forgetHandedLink, handedLink, onHandedLink } from '@/lib/url-state'
import { EdgeSignIn, ErrorLine, LinkByCommand } from '@/routes/onboarding/edge-link'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

/** The launch splash's lockup lands on this box, so it keeps the logo file's own proportions. */
function Logo() {
  return (
    <div data-splash-target className="aspect-[1069/200] w-[211px] shrink-0">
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
 * reaches. It sits in the frame outside the app, with no sidebar or page
 * tabs. "Link another server" and a link handed over by the OS open the same
 * screen.
 */
export function SignInScreen({ client = api }: { client?: Api }) {
  const caps = useCapability()
  // Until the gateway says what it serves, a handed link has no way to go yet.
  const known = useStore((s) => s.capabilities !== null)
  const linkStatus = useStore((s) => s.linkStatus)
  const [link, setLink] = useState(handedLink)
  useEffect(() => onHandedLink(setLink), [])
  const [bar, setBar] = useState<HTMLElement | null>(null)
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
          ? `cloudfield link --claim ${shellQuote(claim.code)}${claim.edge ? ` --edge ${shellQuote(claim.edge)}` : ''}`
          : `cloudfield link ${shellQuote(link.link)}`}
      />
    )
  } else {
    body = (
      <EdgeSignIn
        client={client}
        link={link}
        current={linked && linkStatus?.edge_url && linkStatus.server_id ? { edge: linkStatus.edge_url, server: linkStatus.server_id, open: leave } : undefined}
        bar={bar}
        onLink={setLink}
        onLinked={(result, account) => {
          opened()
          const epoch = useStore.getState().connectionEpoch
          useStore.setState({ githubSetup: account.provider === 'github' && !result.member.pending && result.member.role !== 'viewer'
            ? { edge: result.edge, server: result.server_id, member: result.member.id, epoch, login: account.login, checked: false }
            : null })
        }}
      />
    )
  }

  return (
    <>
      <OutsideFrame
        leading={linked && (
          <Button variant="ghost" size="sm" onClick={leave}>
            <ArrowLeft aria-hidden />
            Back
          </Button>
        )}
        trailing={<span ref={setBar} className="flex min-w-0 items-center" />}
      >
        <div className="mx-auto flex w-full max-w-140 flex-1 flex-col items-center px-6 pt-[12vh] pb-12 sm:pt-[16vh]">
          <Logo />
          <div className="mt-10 flex w-full flex-col items-center">{body}</div>
        </div>
        <div className="flex shrink-0 justify-center px-4 pb-3">
          <UpdateNotice />
        </div>
      </OutsideFrame>
      <UpdateCenter client={client} />
    </>
  )
}
