"use client"

import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { useConfig } from "@/app/providers"
import { Button } from "@/components/ui/button"
import { ForgotPassword } from "@/components/board/forgot-password"
import { StepTitle } from "@/components/board/step-title"
import { Field, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { emailProblem } from "@/lib/email"
import { errorMessage } from "@/lib/errors"
import { pb } from "@/lib/pocketbase"
import { startSendCooldown, verifyKey } from "@/lib/send-cooldown"

export type AuthMode = "signup" | "signin"

export interface AuthErrors {
  email?: string
  password?: string
}

/** Inline validation, on blur and on submit. Pure, for tests. */
export function validateAuth(email: string, password: string, mode: AuthMode): AuthErrors {
  const errors: AuthErrors = {}
  const problem = emailProblem(email)
  if (problem) errors.email = problem
  if (mode === "signup" && password.length < 8) errors.password = "Use at least 8 characters."
  if (mode === "signin" && !password) errors.password = "Enter your password."
  return errors
}

export interface AuthFormProps {
  /** Called once signed in, with how they got there. */
  onSignedIn?: (mode: AuthMode) => void
  /**
   * Called with the address once a new account exists, just before it is signed in, and with ""
   * if that sign-in fails.
   */
  onSigningUp?: (email: string) => void
  initialMode?: AuthMode
  /** Replaces the default heading, e.g. inside the Suggest modal. */
  heading?: string
}

/**
 * Sign up (email and password only; the name defaults to the part before the @) or sign in.
 * Lives in a dialog, which its heading names. When email is on, the dialog follows a sign-up with
 * CheckInbox, and signing in offers "Forgot your password?".
 */
export function AuthForm({ onSignedIn, onSigningUp, initialMode = "signup", heading }: AuthFormProps) {
  const config = useConfig()
  const qc = useQueryClient()
  const [mode, setMode] = useState<AuthMode>(initialMode)
  const [email, setEmail] = useState("")
  const [password, setPassword] = useState("")
  const [website, setWebsite] = useState("") // honeypot: people never see it, bots fill it
  const [touched, setTouched] = useState<{ email?: boolean; password?: boolean }>({})
  const [submitted, setSubmitted] = useState(false)
  const [serverError, setServerError] = useState("")
  const [pending, setPending] = useState(false)
  const [forgot, setForgot] = useState<"no" | "open" | "back">("no")

  const errors = validateAuth(email, password, mode)
  const show = (f: keyof AuthErrors) => (submitted || touched[f] ? errors[f] : undefined)
  const signup = mode === "signup"
  // A field left empty says nothing until submit. Its error would push the links below it down
  // while one of them is being pressed, and the click would be lost.
  const leave = (f: keyof AuthErrors, value: string) => {
    if (value) setTouched((t) => ({ ...t, [f]: true }))
  }

  const submit = async () => {
    setSubmitted(true)
    setServerError("")
    if (errors.email || errors.password) return
    setPending(true)
    try {
      const users = pb.collection("users")
      if (signup) {
        await users.create({ email: email.trim(), password, passwordConfirm: password, website })
        startSendCooldown(verifyKey(email)) // the server has just queued the first one
        onSigningUp?.(email.trim())
      }
      await users.authWithPassword(email.trim(), password)
      // Votes and what's visible depend on who is signed in.
      await qc.invalidateQueries()
      onSignedIn?.(mode)
    } catch (err) {
      if (signup) onSigningUp?.("")
      setServerError(
        errorMessage(err, signup ? "We couldn't create that account. Try again." : "That email and password don't match.")
      )
    } finally {
      setPending(false)
    }
  }

  if (forgot === "open") {
    return <ForgotPassword initialEmail={email} onBack={() => setForgot("back")} onEmailChange={setEmail} />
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
        <StepTitle focus={forgot === "back"}>{heading ?? (signup ? `Join the ${config.appName} board` : "Welcome back")}</StepTitle>
        <p className="mt-2 text-body text-ink-2">
          {signup
            ? config.features.email
              ? `Suggest ideas, stick dots on the ones you want and hear when ${config.appName} adds them.`
              : "Suggest ideas and stick dots on the ones you want."
            : "Sign in to suggest ideas and vote."}
        </p>
      </div>
      <FieldGroup className="gap-[18px]">
        <Field data-invalid={!!show("email")}>
          <FieldLabel htmlFor="auth-email">Email</FieldLabel>
          <Input
            id="auth-email"
            type="email"
            autoComplete="email"
            value={email}
            aria-invalid={!!show("email")}
            onChange={(e) => setEmail(e.target.value)}
            onBlur={() => leave("email", email)}
          />
          <FieldError>{show("email")}</FieldError>
        </Field>
        <Field data-invalid={!!show("password")}>
          <FieldLabel htmlFor="auth-password">Password</FieldLabel>
          <Input
            id="auth-password"
            type="password"
            autoComplete={signup ? "new-password" : "current-password"}
            value={password}
            aria-invalid={!!show("password")}
            onChange={(e) => setPassword(e.target.value)}
            onBlur={() => leave("password", password)}
          />
          {show("password") ? (
            <FieldError>{show("password")}</FieldError>
          ) : (
            signup && <p className="ml-[18px] text-caption text-muted-foreground">At least 8 characters.</p>
          )}
          {!signup && config.features.email && (
            <div className="ml-[18px]">
              <Button type="button" variant="link" size="sm" onClick={() => setForgot("open")}>
                Forgot your password?
              </Button>
            </div>
          )}
        </Field>
      </FieldGroup>
      <input
        type="text"
        name="website"
        tabIndex={-1}
        autoComplete="off"
        aria-hidden
        value={website}
        onChange={(e) => setWebsite(e.target.value)}
        className="absolute -left-[9999px] size-px opacity-0"
      />
      {serverError && (
        <p role="alert" className="text-caption font-medium text-danger">
          {serverError}
        </p>
      )}
      <Button type="submit" className="w-full" disabled={pending} aria-busy={pending}>
        {signup ? "Create account" : "Sign in"}
      </Button>
      <p className="text-center text-label font-normal text-muted-foreground">
        {signup ? "Already have one? " : "New here? "}
        <Button
          type="button"
          variant="link"
          onClick={() => {
            setMode(signup ? "signin" : "signup")
            setSubmitted(false)
            setServerError("")
          }}
        >
          {signup ? "Sign in" : "Create an account"}
        </Button>
      </p>
    </form>
  )
}
