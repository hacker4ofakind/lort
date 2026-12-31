"use client"

import { useEffect, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { useConfig } from "@/app/providers"
import { ResendVerification } from "@/components/board/send-email"
import { PersonAvatar } from "@/components/lort/person-avatar"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { refreshUser, useUser, type User } from "@/lib/auth"
import { errorMessage } from "@/lib/errors"
import { pb } from "@/lib/pocketbase"

/**
 * Name, avatar and sign out, and a way to confirm the email address. The notification switches (It
 * shipped, Changelog, Replies from the team) join in Phase 3B and only when email is on.
 */
export function ProfileDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const user = useUser()
  if (!user) return null
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[420px]">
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
      {features.email && <ConfirmEmailRow user={user} />}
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

/** Shown while the address isn't confirmed, going by a fresh record: it may have been confirmed on another device. */
function ConfirmEmailRow({ user }: { user: User }) {
  const [checked, setChecked] = useState(false)
  const unconfirmed = !user.verified
  useEffect(() => {
    if (!unconfirmed) return
    let gone = false
    void refreshUser().then((ok) => {
      if (!gone && ok) setChecked(true)
    })
    return () => {
      gone = true
    }
  }, [unconfirmed])
  if (!checked || !unconfirmed) return null
  return (
    <div className="flex flex-col gap-2.5 rounded-md bg-surface-2 px-4 py-3">
      <p className="text-label font-normal break-words">
        <b className="font-semibold">{user.email}</b> isn&apos;t confirmed yet
      </p>
      <ResendVerification email={user.email} label="Send the email" size="sm" className="self-start" />
    </div>
  )
}
