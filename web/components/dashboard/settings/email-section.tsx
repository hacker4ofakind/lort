"use client"

import { useState } from "react"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { IconAlertTriangle } from "@tabler/icons-react"
import { toast } from "sonner"
import { EmailDialog } from "@/components/dashboard/settings/email-dialog"
import { SettingsSection } from "@/components/dashboard/settings/section"
import { Bone } from "@/components/lort/bone"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { emailStatus, testEmail, type EmailStatus } from "@/lib/api"
import { errorMessage } from "@/lib/errors"
import { pbAdmin } from "@/lib/pocketbase"
import { keys } from "@/lib/query"

/** What's wrong with sending right now, or null, so the row never looks healthy while nothing goes out. */
export function sendingProblem(s: EmailStatus): string | null {
  const emails = s.waiting === 1 ? "1 email is" : `${s.waiting} emails are`
  if (s.paused === "limit") {
    const rest = s.waiting === 0 ? "" : ` ${emails} waiting and ${s.waiting === 1 ? "goes" : "go"} out when it resets.`
    return `Your provider's sending limit is reached.${rest}`
  }
  if (s.failedLastHour > 0 || s.broken) {
    return `The last emails didn't go out.${s.waiting ? ` ${s.waiting} ${s.waiting === 1 ? "is" : "are"} waiting.` : ""}`
  }
  return null
}

/** Settings → Email: connecting a provider, a test email, and whether emails are going out. */
export function EmailSection() {
  const status = useQuery({ queryKey: keys.email, queryFn: () => emailStatus(pbAdmin), refetchInterval: 30_000, refetchOnWindowFocus: true })
  const [open, setOpen] = useState(false)
  return (
    <SettingsSection id="email" title="Email" lede="Account confirmations, password resets and admin invites.">
      {status.data ? (
        <>
          <EmailRow status={status.data} onSetUp={() => setOpen(true)} />
          <EmailDialog status={status.data} open={open} onOpenChange={setOpen} />
        </>
      ) : status.isError ? (
        <div className="flex flex-wrap items-center gap-4 py-3.5">
          <p className="min-w-0 flex-1 text-label font-normal text-ink-2">{errorMessage(status.error, "Couldn't load your email settings.")}</p>
          <Button variant="secondary" size="sm" onClick={() => void status.refetch()}>
            Try again
          </Button>
        </div>
      ) : (
        <div aria-busy="true" className="flex items-center gap-4 py-3.5">
          <div className="flex flex-1 flex-col gap-2">
            <Bone w={190} h={14} />
            <Bone w="50%" h={12} />
          </div>
          <Bone w={130} h={32} />
        </div>
      )}
    </SettingsSection>
  )
}

function EmailRow({ status: s, onSetUp }: { status: EmailStatus; onSetUp: () => void }) {
  const problem = s.on ? sendingProblem(s) : null
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3 py-3.5">
        {s.on && !problem && <span aria-hidden className="size-2.5 shrink-0 rounded-full bg-status-completed" />}
        <div className="min-w-0 flex-1 basis-56">
          <b className="block text-[15px] font-semibold break-words">
            {s.on ? (s.provider === "resend" ? "Connected through Resend" : `Connected to ${s.host}`) : "Email is off"}
          </b>
          <span className="mt-0.5 block text-caption font-normal break-words text-muted-foreground">
            {s.on ? `Sending as ${s.from}` : "People can still sign up, suggest and vote."}
          </span>
        </div>
        <div className="flex flex-wrap gap-2">
          {s.on && <TestButton />}
          <Button variant={s.on ? "ghost" : "secondary"} size="sm" onClick={onSetUp}>
            {s.on ? "Change" : "Set up email"}
          </Button>
        </div>
      </div>
      {/* Always there, so a problem that shows up later is announced. */}
      <div role="status">
        {problem && (
          <p className="flex items-center gap-2.5 border-t pt-3 text-label font-normal">
            <IconAlertTriangle aria-hidden className="size-4 shrink-0 text-danger" />
            {problem}
          </p>
        )}
      </div>
    </>
  )
}

function TestButton() {
  const qc = useQueryClient()
  const [sending, setSending] = useState(false)
  return (
    <Button
      variant="secondary"
      size="sm"
      disabled={sending}
      focusableWhenDisabled
      aria-busy={sending}
      className="aria-disabled:opacity-50"
      onClick={async () => {
        setSending(true)
        try {
          const { to } = await testEmail(pbAdmin)
          toast(`Sent a test email to ${to}.`)
        } catch (err) {
          toast(errorMessage(err))
        } finally {
          setSending(false)
          await qc.invalidateQueries({ queryKey: keys.email })
        }
      }}
    >
      {sending && <Spinner aria-hidden />}
      Send a test email
    </Button>
  )
}
