"use client"

import { useEffect, useId, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { IconCheck } from "@tabler/icons-react"
import { toast } from "sonner"
import { useConfig } from "@/app/providers"
import { ResendVerification } from "@/components/board/send-email"
import { PersonAvatar } from "@/components/lort/person-avatar"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { setEmailSwitch } from "@/lib/api"
import { refreshUser, useUser, type User } from "@/lib/auth"
import { errorMessage } from "@/lib/errors"
import { isOn, NOTIFY_KINDS, type NotifyKind } from "@/lib/notify"
import { pb } from "@/lib/pocketbase"

/** Name, avatar and sign out. When email is on, also which emails to get and a way to confirm the address. */
export function ProfileDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const user = useUser()
  if (!user) return null
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-[420px]">
        <DialogHeader>
          <DialogTitle>Your profile</DialogTitle>
          <DialogDescription>This is how you appear next to your ideas and comments.</DialogDescription>
        </DialogHeader>
        {/* The popup unmounts when closed, so the form starts fresh each time it opens. */}
        <ProfileForm user={user} onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

function ProfileForm({ user, onDone }: { user: User; onDone: () => void }) {
  const qc = useQueryClient()
  const { features } = useConfig()
  const [name, setName] = useState(user.name)
  const [avatar, setAvatar] = useState<File | null>(null)
  const [error, setError] = useState("")
  const [pending, setPending] = useState(false)

  const save = async () => {
    if (!name.trim()) {
      setError("Pick a name people will see next to your ideas.")
      return
    }
    setPending(true)
    setError("")
    try {
      // The SDK refreshes the saved session when you update your own record.
      await pb.collection("users").update(user.id, avatar ? { name: name.trim(), avatar } : { name: name.trim() })
      await qc.invalidateQueries()
      toast("Saved your profile.")
      onDone()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setPending(false)
    }
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-[18px]"
      onSubmit={(e) => {
        e.preventDefault()
        void save()
      }}
    >
      <div className="flex items-center gap-4">
        <PersonAvatar person={{ id: user.id, name: name || user.name, avatar: user.avatar }} size={56} keyline />
        <Field className="flex-1">
          <FieldLabel htmlFor="profile-avatar">Picture</FieldLabel>
          <Input
            id="profile-avatar"
            type="file"
            accept="image/png,image/jpeg,image/webp,image/gif"
            className="h-10 pt-1.5"
            onChange={(e) => setAvatar(e.target.files?.[0] ?? null)}
          />
        </Field>
      </div>
      <Field data-invalid={!!error}>
        <FieldLabel htmlFor="profile-name">Name</FieldLabel>
        <Input id="profile-name" value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />
        <FieldError>{error}</FieldError>
      </Field>
      {features.email && <Emails user={user} />}
      <div className="flex items-center gap-2">
        <Button
          type="button"
          variant="ghost"
          onClick={async () => {
            pb.authStore.clear()
            await qc.invalidateQueries()
            onDone()
          }}
        >
          Sign out
        </Button>
        <span className="flex-1" />
        <Button type="submit" disabled={pending} aria-busy={pending}>
          Save
        </Button>
      </div>
    </form>
  )
}

/**
 * The email switches, each saved when it's flipped, and a row while the address isn't confirmed. The
 * saved record is fetched again first: another device may have confirmed the address or unsubscribed.
 */
function Emails({ user }: { user: User }) {
  const title = useId()
  const [checked, setChecked] = useState(false)
  // What was flipped here wins over the record, which a refresh that began earlier can still overwrite.
  const [flipped, setFlipped] = useState<Partial<Record<NotifyKind, boolean>>>({})
  const [saving, setSaving] = useState<Partial<Record<NotifyKind, boolean>>>({})
  // Said next to the heading: on a phone a toast would cover the switches.
  const [saved, setSaved] = useState(false)
  useEffect(() => {
    let gone = false
    void refreshUser().then((ok) => {
      if (!gone && ok) setChecked(true)
    })
    return () => {
      gone = true
    }
  }, [])

  const flip = async (kind: NotifyKind, on: boolean) => {
    setFlipped((f) => ({ ...f, [kind]: on }))
    setSaving((s) => ({ ...s, [kind]: true }))
    setSaved(false)
    try {
      await setEmailSwitch(pb, user.id, kind, on)
      setSaved(true)
    } catch (err) {
      setFlipped((f) => ({ ...f, [kind]: !on }))
      toast(errorMessage(err))
    } finally {
      setSaving((s) => ({ ...s, [kind]: false }))
    }
  }

  return (
    <section aria-labelledby={title} className="flex flex-col gap-3.5 border-t pt-[18px]">
      <div className="flex items-center justify-between gap-3">
        <h3 id={title} className="text-label font-semibold">
          Emails
        </h3>
        <span role="status" className="inline-flex items-center gap-1.5 text-caption font-normal text-muted-foreground">
          {saved && (
            <>
              <IconCheck className="size-3.5" stroke={2.6} aria-hidden />
              Saved
            </>
          )}
        </span>
      </div>
      {NOTIFY_KINDS.map(({ kind, label, description }) => (
        <div key={kind} className="flex items-center gap-4">
          <div className="min-w-0 flex-1">
            <label htmlFor={`${title}-${kind}`} className="block text-label">
              {label}
            </label>
            {description && (
              <span id={`${title}-${kind}-about`} className="mt-0.5 block text-caption font-normal text-muted-foreground">
                {description}
              </span>
            )}
          </div>
          <Switch
            id={`${title}-${kind}`}
            aria-describedby={description ? `${title}-${kind}-about` : undefined}
            checked={flipped[kind] ?? isOn(user.notify, kind)}
            // Not disabled while it saves: that would take the keyboard focus away.
            readOnly={!!saving[kind]}
            aria-busy={!!saving[kind]}
            onCheckedChange={(on) => void flip(kind, on)}
          />
        </div>
      ))}
      {checked && !user.verified && (
        <div className="flex flex-col gap-2.5 rounded-md bg-surface-2 px-4 py-3">
          <p className="text-label font-normal break-words">
            <b className="font-semibold">{user.email}</b> isn&apos;t confirmed yet. You&apos;ll get these once it is.
          </p>
          <ResendVerification email={user.email} label="Send the email" size="sm" className="self-start" />
        </div>
      )}
    </section>
  )
}
