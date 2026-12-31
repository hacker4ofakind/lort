"use client"

import { useState } from "react"
import { SendButton } from "@/components/board/send-email"
import { StepTitle } from "@/components/board/step-title"
import { Button } from "@/components/ui/button"
import { Field, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { emailProblem } from "@/lib/email"
import { errorMessage } from "@/lib/errors"
import { pb } from "@/lib/pocketbase"
import { resetKey, startSendCooldown, useSendCooldown } from "@/lib/send-cooldown"

/**
 * Asks for a password reset email, in a dialog. The answer is the same whether or not there's an
 * account, so it tells nobody who has one.
 */
export function ForgotPassword({
  initialEmail,
  onBack,
  onEmailChange,
}: {
  initialEmail: string
  /** Shows "Back to sign in". */
  onBack?: () => void
  onEmailChange?: (email: string) => void
}) {
  const [email, setEmail] = useState(initialEmail)
  const [showProblem, setShowProblem] = useState(false)
  const [sending, setSending] = useState(false)
  const [sentTo, setSentTo] = useState("")
  const [error, setError] = useState("")
  const secondsLeft = useSendCooldown(resetKey(email))
  const problem = showProblem ? emailProblem(email) : undefined

  const submit = async () => {
    setShowProblem(true)
    setError("")
    if (emailProblem(email) || sending || secondsLeft > 0) return
    const to = email.trim()
    setSending(true)
    setSentTo("")
    try {
      await pb.collection("users").requestPasswordReset(to)
      startSendCooldown(resetKey(to))
      setSentTo(to)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setSending(false)
    }
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-[18px]"
      onSubmit={(e) => {
        e.preventDefault()
        void submit()
      }}
    >
      <div>
        <StepTitle focus>Forgot your password?</StepTitle>
        <p className="mt-2 text-body text-ink-2">Enter your email and we&apos;ll send you a link to choose a new one.</p>
      </div>
      <Field data-invalid={!!problem}>
        <FieldLabel htmlFor="forgot-email">Email</FieldLabel>
        <Input
          id="forgot-email"
          type="email"
          autoComplete="email"
          value={email}
          aria-invalid={!!problem}
          onChange={(e) => {
            setEmail(e.target.value)
            onEmailChange?.(e.target.value)
          }}
          onBlur={() => email && setShowProblem(true)}
        />
        <FieldError>{problem}</FieldError>
      </Field>
      <p role="status" className="text-body text-ink-2 empty:hidden">
        {sentTo && `If there's an account for ${sentTo}, a link is on its way. It works for 30 minutes.`}
      </p>
      {error && (
        <p role="alert" className="text-caption font-medium text-danger">
          {error}
        </p>
      )}
      <SendButton type="submit" className="w-full" sending={sending} secondsLeft={secondsLeft}>
        Send the link
      </SendButton>
      {onBack && (
        <div className="text-center">
          <Button type="button" variant="link" onClick={onBack}>
            Back to sign in
          </Button>
        </div>
      )}
    </form>
  )
}
