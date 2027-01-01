"use client"

import { Suspense, useState } from "react"
import Link from "next/link"
import { useSearchParams } from "next/navigation"
import { ClientResponseError } from "pocketbase"
import { useConfig } from "@/app/providers"
import { CardPage } from "@/components/board/step-title"
import { Button, buttonVariants } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { unsubscribe } from "@/lib/api"
import { refreshUser } from "@/lib/auth"
import { errorMessage } from "@/lib/errors"
import { isUnsubscribeKind, UNSUBSCRIBE, type UnsubscribeKind } from "@/lib/notify"
import { pb } from "@/lib/pocketbase"

/** Where "Stop these emails" and "Stop all emails" in a notification point. */
export default function UnsubscribePage() {
  return (
    <main className="flex justify-center px-4 py-10">
      <Suspense>
        <Unsubscribe />
      </Suspense>
    </main>
  )
}

/**
 * Switches emails off when a button is pressed, never on load: mail scanners open links. It needs no
 * sign-in, and works with email off too, because links in old emails keep working.
 */
function Unsubscribe() {
  const params = useSearchParams()
  const token = params.get("token") ?? ""
  const kind = params.get("kind") ?? ""
  const { appName, features } = useConfig()
  const [bad, setBad] = useState(!token || !isUnsubscribeKind(kind))
  const [stopped, setStopped] = useState<UnsubscribeKind | null>(null)
  const [pending, setPending] = useState<UnsubscribeKind | null>(null)
  const [error, setError] = useState("")

  const stop = async (which: UnsubscribeKind) => {
    if (pending) return
    setPending(which)
    setError("")
    try {
      await unsubscribe(pb, token, which)
      setStopped(which)
      void refreshUser() // whoever is signed in here may be the one who unsubscribed
    } catch (err) {
      // Only these say something about the link. Offline, 429 and 5xx keep the buttons.
      if (err instanceof ClientResponseError && (err.status === 400 || err.status === 404)) setBad(true)
      else setError(errorMessage(err))
    } finally {
      setPending(null)
    }
  }

  const back = (
    <Link href="/feedback" className={buttonVariants({ variant: "secondary", className: "w-full" })}>
      Back to the board
    </Link>
  )

  if (stopped) {
    return (
      <CardPage title="You're unsubscribed" changed>
        <p className="text-body break-words text-ink-2">
          {stopped === "all"
            ? `You won't get any more emails from the ${appName} feedback board, except ones you ask for, like a password reset.`
            : `You won't get ${UNSUBSCRIBE[stopped].names} from the ${appName} feedback board any more.`}
        </p>
        {/* With email off, Your profile has no switches. */}
        {features.email && <p className="text-body text-ink-2">Changed your mind? Turn them back on in Your profile.</p>}
        {back}
      </CardPage>
    )
  }

  if (bad || !isUnsubscribeKind(kind)) {
    return (
      <CardPage title="This link doesn't work" changed={!!token && isUnsubscribeKind(kind)}>
        {features.email && <p className="text-body text-ink-2">Sign in and choose your emails in Your profile.</p>}
        {back}
      </CardPage>
    )
  }

  const button = (which: UnsubscribeKind, variant: "default" | "secondary") => (
    <Button
      variant={variant}
      className="w-full"
      disabled={pending !== null}
      focusableWhenDisabled
      aria-busy={pending === which}
      onClick={() => void stop(which)}
    >
      {pending === which && <Spinner aria-hidden />}
      {which === "all" ? "Stop all emails" : "Stop these emails"}
    </Button>
  )
  return (
    <CardPage title={UNSUBSCRIBE[kind].question} changed={false}>
      {error && (
        <p role="alert" className="text-caption font-medium text-danger">
          {error}
        </p>
      )}
      <div className="flex flex-col gap-2.5">
        {button(kind, "default")}
        {kind !== "all" && button("all", "secondary")}
      </div>
    </CardPage>
  )
}
