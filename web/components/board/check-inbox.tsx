"use client"

import { useEffect } from "react"
import { IconMail } from "@tabler/icons-react"
import { ResendVerification } from "@/components/board/send-email"
import { StepTitle } from "@/components/board/step-title"
import { Button } from "@/components/ui/button"
import { refreshUser, useUser } from "@/lib/auth"

const POLL_MS = 5000

/**
 * The step after sign-up when email is on. Confirming is optional, so it can be skipped. The link is
 * often opened on a phone, so this keeps asking the server until the address is confirmed.
 */
export function CheckInbox({ email, onDone }: { email: string; onDone: () => void }) {
  const confirmed = useUser()?.verified ?? false

  useEffect(() => {
    if (confirmed) return
    const check = () => void refreshUser()
    const poll = setInterval(check, POLL_MS)
    window.addEventListener("focus", check)
    return () => {
      clearInterval(poll)
      window.removeEventListener("focus", check)
    }
  }, [confirmed])

  return (
    <div className="flex flex-col items-center gap-[18px] pt-2 text-center">
      <span
        aria-hidden
        className="grid size-[84px] -rotate-[7deg] place-items-center rounded-full border-4 border-keyline bg-primary text-primary-foreground shadow-sticker"
      >
        <IconMail className="size-[34px]" />
      </span>
      <div>
        <StepTitle focus>Check your inbox</StepTitle>
        {!confirmed && (
          <p className="mt-2.5 text-body text-ink-2">
            We&apos;re sending a link to <b className="font-semibold break-words text-foreground">{email}</b>. Confirm it so we can
            tell you when your ideas ship. It can take a few minutes, so check spam too.
          </p>
        )}
        <p role="status" className="mt-2.5 text-body text-ink-2 empty:hidden">
          {confirmed && "Your email is confirmed."}
        </p>
      </div>
      {confirmed ? (
        <Button className="w-full" onClick={onDone}>
          Continue
        </Button>
      ) : (
        <>
          <ResendVerification email={email} label="Resend the email" className="w-full" />
          <div className="w-full border-t pt-4">
            <p className="text-label font-normal text-muted-foreground">
              Don&apos;t have time?{" "}
              <Button type="button" variant="link" onClick={onDone}>
                Skip for now
              </Button>
            </p>
            <p className="mt-1.5 text-caption font-normal text-muted-foreground">
              You can still suggest and vote. You just won&apos;t get emails.
            </p>
          </div>
        </>
      )}
    </div>
  )
}
