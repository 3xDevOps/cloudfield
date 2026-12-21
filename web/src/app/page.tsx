import ClientRuntime from './client-runtime'

export default function Page() {
  return (
    <>
      <ClientRuntime />
      {/* Outside the client-only boundary, so React hydrates this node and its running fade instead of replacing it. */}
      <div aria-hidden="true" className="grid h-full place-items-center [[data-app]~&]:hidden">
        <div
          className="h-36 max-h-[24vh] w-52 animate-[fade-in_var(--duration-200)_var(--ease-enter)_var(--duration-300)_backwards] bg-text/(--tone-soft) motion-reduce:animate-[fade-in_var(--duration-200)_step-end_var(--duration-300)_backwards]"
          style={{ mask: 'url(/cloudfield-mark.svg) center / contain no-repeat' }}
        />
      </div>
    </>
  )
}
