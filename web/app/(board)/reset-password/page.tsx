"use client"

import { Suspense, useState } from "react"
import Link from "next/link"
import { useSearchParams } from "next/navigation"
import { ClientResponseError, getTokenPayload } from "pocketbase"
import { useConfig } from "@/app/providers"
import { ForgotPassword } from "@/components/board/forgot-password"
import { CardPage } from "@/components/board/step-title"
import { Button, buttonVariants } from "@/components/ui/button"
import { Dialog, DialogContent, DialogTrigger } from "@/components/ui/dialog"
import { Field, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { errorMessage } from "@/lib/errors"
import { pb } from "@/lib/pocketbase"

/** Where the reset email and the team's "Copy password reset link" point. Works without email. */
export default function ResetPasswordPage() {
  return (
    <main className="flex justify-center px-4 py-10">
      <Suspense>
        <ResetPassword />
      </Suspense>
    </main>
  )
}

/** The server refused the link itself, not the password. */
const linkRefused = (err: unknown) => err instanceof ClientResponseError && err.status === 400 && !!err.response?.data?.token

function ResetPassword() {
  const token = useSearchParams().get("token") ?? ""
  const { features } = useConfig()
  const [password, setPassword] = useState("")
  const [confirm, setConfirm] = useState("")
  const [error, setError] = useState("")
  const [state, setState] = useState<"ask" | "done" | "expired">(token ? "ask" : "expired")
  const [changed, setChanged] = useState(false)
  const [pending, setPending] = useState(false)

  const submit = async () => {
    if (password.length < 8) return setError("Use at least 8 characters.")
    if (password !== confirm) return setError("The two passwords don't match.")
    setPending(true)
    setError("")
    const session = pb.authStore.token
    try {
      await pb.collection("users").confirmPasswordReset(token, password, confirm)
      // The new password ended this account's sessions: drop the one saved here, or the top bar
      // keeps someone signed in who isn't. A sign-in made meanwhile, or another account, stays.
      if (pb.authStore.token === session && pb.authStore.record?.id === getTokenPayload(token).id) pb.authStore.clear()
      setState("done")
      setChanged(true)
    } catch (err) {
      if (linkRefused(err)) {
        setState("expired")
        setChanged(true)
      } else setError(errorMessage(err, "We couldn't save your new password. Please try again."))
    } finally {
      setPending(false)
    }
  }

  if (state === "done") {
    return (
      <CardPage title="You're all set" changed={changed}>
        <p className="text-body text-ink-2">Sign in with your new password from the top bar.</p>
        <Link href="/feedback" className={buttonVariants({ variant: "secondary", className: "w-full" })}>
          Back to the board
        </Link>
      </CardPage>
    )
  }

  if (state === "expired") {
    return (
      <CardPage title="This link has expired" changed={changed}>
        {features.email ? (
          <>
            <p className="text-body text-ink-2">Reset links work once, for 30 minutes.</p>
            <Dialog>
              <DialogTrigger render={<Button className="w-full" />}>Send a new link</DialogTrigger>
              <DialogContent className="sm:max-w-[420px]">
                {/* The token's payload names the email, even when the token no longer works. */}
                <ForgotPassword initialEmail={String(getTokenPayload(token).email ?? "")} />
              </DialogContent>
            </Dialog>
          </>
        ) : (
          <p className="text-body text-ink-2">Ask the team for a new one.</p>
        )}
      </CardPage>
    )
  }

  return (
    <CardPage title="Choose a new password" changed={false}>
      <p className="-mt-2.5 text-body text-ink-2">Pick something you&apos;ll remember.</p>
      <form
        noValidate
        className="flex flex-col gap-[18px]"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <FieldGroup className="gap-[18px]">
          <Field>
            <FieldLabel htmlFor="reset-password">New password</FieldLabel>
            <Input id="reset-password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <Field data-invalid={!!error}>
            <FieldLabel htmlFor="reset-confirm">Type it again</FieldLabel>
            <Input id="reset-confirm" type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
            <FieldError>{error}</FieldError>
          </Field>
        </FieldGroup>
        <Button type="submit" className="w-full" disabled={pending} aria-busy={pending}>
          Save password
        </Button>
      </form>
    </CardPage>
  )
}
