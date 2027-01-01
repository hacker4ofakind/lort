"use client"

// Reading the signed-in record from PocketBase in React.
//
// LocalAuthStore returns a new record object on every read, so handing authStore.record to
// useSyncExternalStore makes React see a change on every render and loop forever. The
// snapshot is the record as a JSON string instead (equal between reads), parsed with useMemo.
import { useMemo, useSyncExternalStore } from "react"
import { ClientResponseError, type RecordModel } from "pocketbase"
import { pb, pbAdmin, type Client } from "@/lib/pocketbase"

export interface User {
  id: string
  email: string
  name: string
  avatar: string
  verified: boolean
  isAdmin: boolean
  banned: boolean
  /** Which emails they get (lib/notify.ts). The server only shows it to the person themself. */
  notify?: unknown
}

export interface Admin {
  id: string
  email: string
}

function snapshot(c: Client): string {
  return c.authStore.isValid ? JSON.stringify(c.authStore.record) : "null"
}

const subscribers = new Map<Client, (cb: () => void) => () => void>()

function subscribe(c: Client) {
  let fn = subscribers.get(c)
  if (!fn) {
    fn = (cb) => c.authStore.onChange(() => cb())
    subscribers.set(c, fn)
  }
  return fn
}

export function useAuthRecord<T>(c: Client): T | null {
  const snap = useSyncExternalStore(subscribe(c), () => snapshot(c), () => "null")
  return useMemo(() => JSON.parse(snap) as T | null, [snap])
}

/** The signed-in board user, or null. */
export function useUser() {
  return useAuthRecord<User>(pb)
}

/**
 * Fetches the signed-in board user's record again: a link opened on another device confirms the
 * address there, and this browser's saved copy doesn't know. The answer is only saved for the
 * session that asked, so one arriving after a sign-out can't bring the session back. When another
 * refresh got there first (it changes the token), the saved record is already fresh. False when
 * it couldn't be fetched or the person has gone.
 */
export async function refreshUser(): Promise<boolean> {
  const session = pb.authStore.token
  const user = pb.authStore.record?.id
  if (!pb.authStore.isValid) return false
  try {
    const res = await pb.send<{ token: string; record: RecordModel }>("/api/collections/users/auth-refresh", { method: "POST" })
    if (pb.authStore.token !== session) return !!user && pb.authStore.record?.id === user
    pb.authStore.save(res.token, res.record)
    return true
  } catch {
    return false
  }
}

/**
 * After `userId`'s password changed: signs this browser out if the server no longer accepts the
 * session saved here for them. A sign-in made with the new password is accepted and stays.
 */
export async function dropEndedSession(userId: string) {
  const session = pb.authStore.token
  if (!session || pb.authStore.record?.id !== userId) return
  try {
    await pb.send("/api/collections/users/auth-refresh", { method: "POST" })
  } catch (err) {
    if (err instanceof ClientResponseError && err.status === 401 && pb.authStore.token === session) pb.authStore.clear()
  }
}

/** The signed-in dashboard admin (a superuser), or null. */
export function useAdmin() {
  return useAuthRecord<Admin>(pbAdmin)
}
