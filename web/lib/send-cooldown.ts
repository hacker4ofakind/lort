"use client"

import { useSyncExternalStore } from "react"

// How long a button that sends an email stays off after sending: the server ignores a second
// request for the same person within a minute. Kept per person and kind outside React, so closing
// a dialog doesn't reset it.
export const SEND_COOLDOWN_SECONDS = 60

const until = new Map<string, number>()
const listeners = new Set<() => void>()

export const verifyKey = (email: string) => `verify:${email.trim().toLowerCase()}`
export const resetKey = (email: string) => `reset:${email.trim().toLowerCase()}`

export function startSendCooldown(key: string) {
  until.set(key, Date.now() + SEND_COOLDOWN_SECONDS * 1000)
  listeners.forEach((l) => l())
}

function subscribe(onChange: () => void) {
  listeners.add(onChange)
  const tick = setInterval(onChange, 1000)
  return () => {
    listeners.delete(onChange)
    clearInterval(tick)
  }
}

const secondsLeft = (key: string) => Math.max(0, Math.ceil(((until.get(key) ?? 0) - Date.now()) / 1000))

/** Seconds until another email of this kind can be sent to this person; 0 when it can. */
export function useSendCooldown(key: string): number {
  return useSyncExternalStore(
    subscribe,
    () => secondsLeft(key),
    () => 0
  )
}
