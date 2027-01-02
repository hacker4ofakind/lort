"use client"

import { useState } from "react"
import { useRouter } from "next/navigation"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Segmented } from "@/components/lort/segmented"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldLabel, FieldTitle } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import { saveEmail, turnOffEmail, type EmailInput, type EmailProvider, type EmailStatus } from "@/lib/api"
import { emailProblem } from "@/lib/email"
import { errorMessage } from "@/lib/errors"
import { pbAdmin } from "@/lib/pocketbase"
import { keys } from "@/lib/query"

type FieldName = "from" | "secret" | "host" | "port" | "address"

/** The saved secret still fits: same provider, and for SMTP the same server and username. */
export function keepsSecret(s: EmailStatus, v: EmailInput): boolean {
  if (!s.hasSecret || s.provider !== v.provider) return false
  return v.provider === "resend" || (s.host === v.host.trim() && s.port === v.port && s.username === v.username.trim())
}

/** Inline validation, on blur and on submit. Pure, for tests. */
export function validateEmailSetup(v: EmailInput, s: EmailStatus): Partial<Record<FieldName, string>> {
  const errors: Partial<Record<FieldName, string>> = {}
  if (emailProblem(v.from)) errors.from = "Enter a sender address like updates@yoursite.com."
  if (!v.postalAddress.trim()) errors.address = "Enter your name or business name and your postal address."
  const needsSecret = !v.secret.trim() && !keepsSecret(s, v)
  if (v.provider === "resend") {
    if (needsSecret) errors.secret = "Paste your Resend API key."
    return errors
  }
  if (!v.host.trim() || /[\s/:@]/.test(v.host.trim())) errors.host = "Enter your mail server's address, like smtp.yoursite.com."
  if (!Number.isInteger(v.port) || v.port < 1 || v.port > 65535) errors.port = "Enter a port, like 587 or 465."
  if (v.username.trim() && needsSecret) errors.secret = "Enter the password for this mail server."
  return errors
}

/** Gmail and Yahoo expect it from anyone who sends a lot, and Resend treats it as optional. */
const DMARC = (
  <>
    If your domain has no DMARC record yet, add one: a TXT record named <code className="font-mono text-[13px]">_dmarc</code> with the value{" "}
    <code className="font-mono text-[13px]">v=DMARC1; p=none</code>.
  </>
)

/** Connects Resend or any SMTP server, and turns email off. The server checks the connection before it saves. */
export function EmailDialog({ status, open, onOpenChange }: { status: EmailStatus; open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-[520px]">
        {/* The popup unmounts when closed, so the form starts from the saved values each time. */}
        <EmailForm status={status} onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

function EmailForm({ status: opened, onDone }: { status: EmailStatus; onDone: () => void }) {
  const qc = useQueryClient()
  const router = useRouter()
  // The status refetches in the background; the form keeps comparing with what it opened on.
  const [s] = useState(opened)
  const smtp = s.provider === "smtp"
  const [provider, setProvider] = useState<EmailProvider>(s.provider)
  const [from, setFrom] = useState(s.from || s.suggestedFrom)
  const [key, setKey] = useState("")
  const [host, setHost] = useState(smtp ? s.host : "")
  const [port, setPort] = useState(String(smtp ? s.port : 587))
  const [username, setUsername] = useState(smtp ? s.username : "")
  const [password, setPassword] = useState("")
  const [address, setAddress] = useState(s.postalAddress)
  const [touched, setTouched] = useState<Partial<Record<FieldName, boolean>>>({})
  const [submitted, setSubmitted] = useState(false)
  const [error, setError] = useState("")
  const [saving, setSaving] = useState(false)
  const [confirming, setConfirming] = useState(false)

  const input: EmailInput = { provider, from: from.trim(), secret: provider === "resend" ? key : password, host: host.trim(), port: Number(port), username: username.trim(), postalAddress: address.trim() }
  const errors = validateEmailSetup(input, s)
  const problem = (f: FieldName) => (submitted || touched[f] ? errors[f] : undefined)
  // A field left empty says nothing until submit: its error would move the buttons mid-click.
  const blur = (f: FieldName) => (e: React.FocusEvent<HTMLInputElement | HTMLTextAreaElement>) => {
    if (e.target.value) setTouched((t) => ({ ...t, [f]: true }))
  }
  const savedHint = keepsSecret(s, input) ? "Saved. Leave empty to keep it." : undefined

  // router.refresh() re-renders the server layout, which reads whether email is on from X-Lort-Config.
  const submit = async () => {
    setSubmitted(true)
    setError("")
    if (saving || Object.keys(errors).length > 0) return
    setSaving(true)
    try {
      qc.setQueryData(keys.email, await saveEmail(pbAdmin, input))
      router.refresh()
      toast("Email is on.")
      onDone()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setSaving(false)
    }
  }

  const turnOff = async () => {
    setConfirming(false)
    setError("")
    try {
      await turnOffEmail(pbAdmin)
      await qc.invalidateQueries({ queryKey: keys.email })
      router.refresh()
      toast("Email is off.")
      onDone()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        // React bubbles events through portals: the confirm dialog isn't part of this form.
        if (e.target === e.currentTarget) void submit()
      }}
    >
      <DialogHeader>
        <DialogTitle>{s.on ? "Change how email is sent" : "Set up email"}</DialogTitle>
        <DialogDescription>Lort sends emails in your app&apos;s name, through your own account.</DialogDescription>
      </DialogHeader>

      <Field>
        <FieldTitle>Send through</FieldTitle>
        <div>
          <Segmented
            aria-label="Send through"
            options={[
              { value: "resend", label: "Resend" },
              { value: "smtp", label: "Other SMTP" },
            ]}
            value={provider}
            onValueChange={(v) => {
              setProvider(v as EmailProvider)
              setTouched({})
              setSubmitted(false)
              setError("")
            }}
          />
        </div>
      </Field>

      {provider === "resend" ? (
        <>
          <ol className="list-decimal space-y-1 pl-5 text-label font-normal text-ink-2">
            <li>
              Create a free account at{" "}
              <a href="https://resend.com" target="_blank" rel="noreferrer" className="font-semibold text-primary-text underline underline-offset-[3px]">
                resend.com
              </a>
              .
            </li>
            <li>Add your domain under Domains.</li>
            <li>Add the DNS records it shows and wait until it says Verified.</li>
            <li>{DMARC}</li>
            <li>Create an API key and paste it here.</li>
          </ol>
          <Field data-invalid={!!problem("secret")}>
            <FieldLabel htmlFor="email-key">Resend API key</FieldLabel>
            <Input
              id="email-key"
              type="password"
              autoComplete="off"
              placeholder={savedHint}
              value={key}
              aria-invalid={!!problem("secret")}
              onChange={(e) => setKey(e.target.value)}
              onBlur={blur("secret")}
            />
            <FieldError>{problem("secret")}</FieldError>
          </Field>
        </>
      ) : (
        <>
          <p className="text-label font-normal text-ink-2">Your domain needs the SPF and DKIM records your mail provider gives you. {DMARC}</p>
          <div className="grid gap-5 sm:grid-cols-[minmax(0,1fr)_120px] sm:gap-3">
            <Field data-invalid={!!problem("host")}>
              <FieldLabel htmlFor="email-host">Host</FieldLabel>
              <Input
                id="email-host"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="smtp.yoursite.com"
                value={host}
                aria-invalid={!!problem("host")}
                onChange={(e) => setHost(e.target.value)}
                onBlur={blur("host")}
              />
              <FieldError>{problem("host")}</FieldError>
            </Field>
            <Field data-invalid={!!problem("port")}>
              <FieldLabel htmlFor="email-port">Port</FieldLabel>
              <Input
                id="email-port"
                inputMode="numeric"
                autoComplete="off"
                value={port}
                aria-invalid={!!problem("port")}
                onChange={(e) => setPort(e.target.value)}
                onBlur={blur("port")}
              />
              <FieldError>{problem("port")}</FieldError>
            </Field>
          </div>
          <Field>
            <FieldLabel htmlFor="email-username">
              Username <span className="font-medium text-muted-foreground">(leave empty if it needs none)</span>
            </FieldLabel>
            <Input
              id="email-username"
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
            />
          </Field>
          <Field data-invalid={!!problem("secret")}>
            <FieldLabel htmlFor="email-password">Password</FieldLabel>
            <Input
              id="email-password"
              type="password"
              autoComplete="new-password"
              placeholder={savedHint}
              value={password}
              aria-invalid={!!problem("secret")}
              onChange={(e) => setPassword(e.target.value)}
              onBlur={blur("secret")}
            />
            <FieldError>{problem("secret")}</FieldError>
          </Field>
        </>
      )}

      <Field data-invalid={!!problem("from")}>
        <FieldLabel htmlFor="email-from">Send emails from</FieldLabel>
        <Input
          id="email-from"
          type="email"
          autoComplete="off"
          value={from}
          aria-invalid={!!problem("from")}
          onChange={(e) => setFrom(e.target.value)}
          onBlur={blur("from")}
        />
        <FieldError>{problem("from")}</FieldError>
      </Field>

      <Field data-invalid={!!problem("address")}>
        <FieldLabel htmlFor="email-address">Your name and postal address</FieldLabel>
        <Textarea
          id="email-address"
          rows={3}
          maxLength={300}
          autoComplete="off"
          placeholder={"Your name or business\nStreet or PO box\nCity, postcode, country"}
          value={address}
          aria-invalid={!!problem("address")}
          aria-describedby="email-address-hint"
          onChange={(e) => setAddress(e.target.value)}
          onBlur={blur("address")}
        />
        <FieldDescription id="email-address-hint">
          Shown at the end of news and changelog emails, as anti-spam laws require. Everyone who gets one can see it.
        </FieldDescription>
        <FieldError>{problem("address")}</FieldError>
      </Field>

      {error && (
        <p role="alert" className="text-label font-medium text-danger">
          {error}
        </p>
      )}

      <DialogFooter>
        {s.on && (
          <AlertDialog open={confirming} onOpenChange={setConfirming}>
            <AlertDialogTrigger render={<Button type="button" variant="destructive" disabled={saving} className="sm:mr-auto" />}>Turn off email</AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>Turn off email?</AlertDialogTitle>
                <AlertDialogDescription>Emails that are still waiting won&apos;t be sent.</AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>Keep it on</AlertDialogCancel>
                <AlertDialogAction variant="destructive" onClick={() => void turnOff()}>
                  Turn off
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        )}
        <Button type="button" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={saving} focusableWhenDisabled aria-busy={saving} className="aria-disabled:opacity-50">
          {saving && <Spinner aria-hidden />}
          {saving ? "Checking the connection…" : "Save"}
        </Button>
      </DialogFooter>
    </form>
  )
}
