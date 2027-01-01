"use client"

import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { undoToast } from "@/components/lort/undo-toast"
import { setStatus, undoComplete, type StatusChange } from "@/lib/api"
import { errorMessage } from "@/lib/errors"
import { people } from "@/lib/notify"
import { pbAdmin } from "@/lib/pocketbase"
import { keys } from "@/lib/query"
import { STATUS_META, type TriageActionId } from "@/lib/status"

/** Seconds a completion can be undone; matches the server's UndoWindow. */
export const UNDO_SECONDS = 60

/** The toast for a status change: roadmap moves are named, a completion offers Undo. Pure, for tests. */
export function changeMessage(ch: StatusChange): string | null {
  if (ch.to === "completed") return "Marked as completed"
  if (ch.roadmap === "added") return "Added to the roadmap"
  if (ch.roadmap === "removed") return "Taken off the roadmap"
  return null
}

export interface CompletionToastOptions {
  /** Names the request: "Marked “Dark mode” as completed". The triage bar's page already shows it, so it leaves it out. */
  title?: string
  change: StatusChange
  onUndo: () => void
  /** Sonner id, so a request's toast can be dismissed when it moves again. */
  id?: string | number
}

/**
 * The 60-second Undo toast for a completion, from the triage bar and from a drop on the roadmap. It
 * says how many people will get an email, which waits out the same window.
 */
export function completionToast({ title, change, onUndo, id }: CompletionToastOptions) {
  if (change.to !== "completed") return
  const told = change.people > 0 ? ` · ${people(change.people)} will be notified` : ""
  undoToast({ message: `${title ? `Marked “${title}” as completed` : "Marked as completed"}${told}`, seconds: UNDO_SECONDS, onUndo, id })
}

/** Applies status actions from the triage bar and the status chip, with the spec's toasts. */
export function useTriage(requestId: string) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState<TriageActionId | null>(null)

  const refresh = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ["request"] }),
      qc.invalidateQueries({ queryKey: ["requests"] }),
      qc.invalidateQueries({ queryKey: ["queue"] }),
      qc.invalidateQueries({ queryKey: keys.stats }),
    ])
  }

  const undo = async () => {
    try {
      const back = await undoComplete(pbAdmin, requestId)
      toast(`Moved back to ${STATUS_META[back.to].label}`)
    } catch (err) {
      toast(errorMessage(err))
    }
    await refresh()
  }

  const apply = async (action: TriageActionId) => {
    setBusy(action)
    try {
      const ch = await setStatus(pbAdmin, requestId, action)
      await refresh()
      if (ch.to === "completed") completionToast({ change: ch, onUndo: undo })
      else {
        const message = changeMessage(ch)
        if (message) toast(message)
      }
    } catch (err) {
      toast(errorMessage(err))
    } finally {
      setBusy(null)
    }
  }

  return { apply, busy }
}
