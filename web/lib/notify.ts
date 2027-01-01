// The emails people can switch off, and the words for them.

export type NotifyKind = "shipped" | "changelog" | "replies"

export const NOTIFY_KINDS: { kind: NotifyKind; label: string; description: string }[] = [
  { kind: "shipped", label: "It shipped", description: "When something you suggested or voted for is done." },
  { kind: "changelog", label: "Changelog", description: "New posts about what the team shipped." },
  { kind: "replies", label: "Replies from the team", description: "When the team answers an idea you suggested or commented on." },
]

/** Whether someone gets a kind of email. Like on the server, only an explicit false is off. */
export function isOn(notify: unknown, kind: NotifyKind): boolean {
  return (notify as Partial<Record<NotifyKind, unknown>> | null | undefined)?.[kind] !== false
}

/** What an unsubscribe link asks, and what it stops. */
export const UNSUBSCRIBE: Record<NotifyKind | "all", { question: string; names: string }> = {
  shipped: { question: "Stop emails about shipped ideas?", names: "emails about shipped ideas" },
  changelog: { question: "Stop changelog emails?", names: "changelog emails" },
  replies: { question: "Stop emails about replies?", names: "emails about replies" },
  all: { question: "Stop all emails?", names: "" },
}

export type UnsubscribeKind = keyof typeof UNSUBSCRIBE

export function isUnsubscribeKind(v: string): v is UnsubscribeKind {
  return Object.hasOwn(UNSUBSCRIBE, v)
}

/** "1 person", "61 people". */
export function people(n: number): string {
  return n === 1 ? "1 person" : `${n} people`
}
