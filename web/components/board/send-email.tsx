"use client"

import { useState } from "react"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { pb } from "@/lib/pocketbase"
import { startSendCooldown, useSendCooldown, verifyKey } from "@/lib/send-cooldown"
import { cn } from "@/lib/utils"

/**
 * A button that sends an email: a spinner while it does, then off for a minute with the seconds
 * left. It keeps the focus while it's off, so a keyboard user doesn't lose their place.
 */
export function SendButton({
  sending,
  secondsLeft,
  children,
  ...props
}: { sending: boolean; secondsLeft: number; children: string } & React.ComponentProps<typeof Button>) {
  const off = sending || secondsLeft > 0
  return (
    <Button {...props} disabled={off} focusableWhenDisabled aria-busy={sending} className={cn("aria-disabled:opacity-50", props.className)}>
      {sending && <Spinner aria-hidden />}
      {children} {secondsLeft > 0 && <span className="tabular-nums">({secondsLeft} s)</span>}
    </Button>
  )
}

/** Sends the "confirm your email" email again, and says so. */
export function ResendVerification({
  email,
  label,
  size,
  className,
}: {
  email: string
  label: string
  size?: "default" | "sm"
  className?: string
}) {
  const secondsLeft = useSendCooldown(verifyKey(email))
  const [sending, setSending] = useState(false)
  const [sent, setSent] = useState(false)
  const [error, setError] = useState("")

  const send = async () => {
    setSending(true)
    setSent(false)
    setError("")
    try {
      await pb.collection("users").requestVerification(email)
      startSendCooldown(verifyKey(email))
      setSent(true)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setSending(false)
    }
  }

  return (
    <>
      <SendButton type="button" variant="secondary" size={size} className={className} sending={sending} secondsLeft={secondsLeft} onClick={() => void send()}>
        {label}
      </SendButton>
      <p role="status" className="text-caption text-ink-2 empty:hidden">
        {sent && `On its way to ${email}`}
      </p>
      {error && (
        <p role="alert" className="text-caption font-medium text-danger">
          {error}
        </p>
      )}
    </>
  )
}
