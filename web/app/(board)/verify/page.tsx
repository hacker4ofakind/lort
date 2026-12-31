"use client"

import { Suspense, useState } from "react"
import Link from "next/link"
import { useSearchParams } from "next/navigation"
import { ClientResponseError } from "pocketbase"
import { useConfig } from "@/app/providers"
import { ResendVerification } from "@/components/board/send-email"
import { CardPage } from "@/components/board/step-title"
import { Button, buttonVariants } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { refreshUser, useUser } from "@/lib/auth"
import { errorMessage } from "@/lib/errors"
import { pb } from "@/lib/pocketbase"

/** Where the "Confirm your email" email points. */
export default function VerifyPage() {
  return (
    <main className="flex justify-center px-4 py-10">
      <Suspense>
        <Verify />
      </Suspense>
    </main>
  )
}

/**
 * Confirms only when the button is pressed, never on load: mail scanners open links and some run
 * scripts, and confirming would vouch for an account someone else made with this address.
 */
function Verify() {
  const token = useSearchParams().get("token") ?? ""
  const { features } = useConfig()
  const user = useUser()
  const [state, setState] = useState<"ask" | "done" | "expired">(token ? "ask" : "expired")
  const [changed, setChanged] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState("")

  const confirm = async () => {
    setPending(true)
    setError("")
    try {
      await pb.collection("users").confirmVerification(token)
      setState("done")
      setChanged(true)
      await refreshUser() // whoever is signed in here may be the one who confirmed
    } catch (err) {
      // Only a 400 says something about the link. Offline, 429 and 5xx keep the button.
      if (err instanceof ClientResponseError && err.status === 400) {
        await refreshUser()
        setState("expired")
        setChanged(true)
      } else setError(errorMessage(err))
    } finally {
      setPending(false)
    }
  }

  const back = (
    <Link href="/feedback" className={buttonVariants({ variant: "secondary", className: "w-full" })}>
      Back to the board
    </Link>
  )

  if (state === "done") {
    return (
      <CardPage title="Your email is confirmed" changed={changed}>
        <p className="text-body text-ink-2">Thanks! You&apos;re all set.</p>
        {back}
      </CardPage>
    )
  }

  if (state === "expired") {
    return (
      <CardPage title="This link has expired" changed={changed}>
        {user?.verified ? (
          <p className="text-body text-ink-2">Your email is already confirmed, so there&apos;s nothing left to do.</p>
        ) : !features.email ? null : user ? (
          <ResendVerification email={user.email} label="Send a new one" className="w-full" />
        ) : (
          <p className="text-body text-ink-2">Sign in, then send a new one from Your profile.</p>
        )}
        {back}
      </CardPage>
    )
  }

  return (
    <CardPage title="Confirm your email" changed={false}>
      <p className="text-body text-ink-2">Press the button to confirm this address is yours.</p>
      {error && (
        <p role="alert" className="text-caption font-medium text-danger">
          {error}
        </p>
      )}
      <Button className="w-full" disabled={pending} focusableWhenDisabled aria-busy={pending} onClick={() => void confirm()}>
        {pending && <Spinner aria-hidden />}
        Confirm my email
      </Button>
    </CardPage>
  )
}
