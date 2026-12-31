"use client"

import { useEffect, useRef } from "react"
import { DialogTitle } from "@/components/ui/dialog"

const LOOK = "font-display text-[26px] leading-[31px] font-bold tracking-[-0.01em] outline-none"

/** Focuses the element when `focus` turns true, or on every change of `key` while it is. */
function useFocusOn(focus: boolean, key?: unknown) {
  const ref = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    if (focus) ref.current?.focus()
  }, [focus, key])
  return ref
}

/**
 * The heading of one step in an account dialog, which is also the dialog's title. focus moves the
 * keyboard and screen readers to it: set it on a step that replaced another one.
 */
export function StepTitle({ focus = false, children }: { focus?: boolean; children: string }) {
  const ref = useFocusOn(focus)
  return (
    <DialogTitle ref={ref} tabIndex={-1} className={LOOK}>
      {children}
    </DialogTitle>
  )
}

/** The same for a card on a page (/verify, /reset-password). Focus follows the title once it changes. */
export function CardPage({ title, changed, children }: { title: string; changed: boolean; children: React.ReactNode }) {
  const ref = useFocusOn(changed, title)
  return (
    <section className="flex w-[420px] max-w-full flex-col gap-[18px] rounded-xl border bg-card px-[30px] pt-8 pb-7">
      <h1 ref={ref} tabIndex={-1} className={LOOK}>
        {title}
      </h1>
      {children}
    </section>
  )
}
