"use client"

import { createContext, useCallback, useContext, useRef, useState } from "react"
import { useConfig } from "@/app/providers"
import { AuthForm } from "@/components/board/auth-form"
import { CheckInbox } from "@/components/board/check-inbox"
import { Dialog, DialogContent } from "@/components/ui/dialog"
import { pb } from "@/lib/pocketbase"

type RequireUser = (then?: () => void) => void

const AuthGateContext = createContext<RequireUser | null>(null)

/**
 * Hosts the account dialog for the public site. requireUser(then) runs `then` straight away
 * for a signed-in visitor, or opens the dialog and runs it after they sign in or sign up
 * (a sticker click becomes a vote once they're in).
 */
export function AuthGateProvider({ children }: { children: React.ReactNode }) {
  const { features } = useConfig()
  const [open, setOpen] = useState(false)
  const [inbox, setInbox] = useState("") // the address whose inbox step is showing
  const opener = useRef<Element | null>(null)
  const pending = useRef<(() => void) | undefined>(undefined)

  const requireUser = useCallback<RequireUser>((then) => {
    if (pb.authStore.isValid) {
      then?.()
      return
    }
    pending.current = then
    opener.current = document.activeElement
    setInbox("")
    setOpen(true)
  }, [])

  return (
    <AuthGateContext.Provider value={requireUser}>
      {children}
      <Dialog
        open={open}
        onOpenChange={(o) => {
          setOpen(o)
          if (!o) pending.current = undefined
        }}
        // Once it has faded out, so the sign-up form doesn't flash while it does.
        onOpenChangeComplete={(o) => {
          if (!o) setInbox("")
        }}
      >
        <DialogContent
          className="sm:max-w-[420px]"
          // Signing in replaces some of the buttons that open this ("Sign in" itself), and focus would
          // fall to the page. It goes to the account menu then.
          finalFocus={() => opener.current?.isConnected || accountButton()}
        >
          {inbox ? (
            <CheckInbox email={inbox} onDone={() => setOpen(false)} />
          ) : (
            <AuthForm
              onSignedIn={(mode) => {
                // What they came to do (a vote) happens now, not when the inbox step closes, so
                // closing the dialog can't lose it.
                const then = pending.current
                pending.current = undefined
                if (mode === "signup" && features.email) setInbox(String(pb.authStore.record?.email ?? ""))
                else setOpen(false)
                then?.()
              }}
            />
          )}
        </DialogContent>
      </Dialog>
    </AuthGateContext.Provider>
  )
}

/** The account menu's button that's on screen: phones and wider screens each have their own. */
function accountButton(): HTMLElement | null {
  const all = [...document.querySelectorAll<HTMLElement>("[data-account]")]
  return all.find((el) => el.checkVisibility?.() ?? true) ?? null
}

/** Outside the public site (the dashboard, where the admin is always signed in) it just runs `then`. */
export function useRequireUser(): RequireUser {
  return useContext(AuthGateContext) ?? runIfSignedIn
}

function runIfSignedIn(then?: () => void) {
  if (pb.authStore.isValid) then?.()
}
