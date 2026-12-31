"use client"

import { useQuery } from "@tanstack/react-query"
import { useConfig } from "@/app/providers"
import { AlertBar, AlertRow } from "@/components/dashboard/alert-bar"
import { emailStatus } from "@/lib/api"
import { pbAdmin } from "@/lib/pocketbase"
import { keys } from "@/lib/query"

const FAILURES = 5

/** On every dashboard page while emails keep failing. Never while email is off. */
export function EmailBanner() {
  const { features } = useConfig()
  const q = useQuery({
    queryKey: keys.email,
    queryFn: () => emailStatus(pbAdmin),
    enabled: features.email,
    refetchInterval: 60_000,
    refetchOnWindowFocus: true,
  })
  if (!features.email || !q.data?.on || (q.data.failedLastHour < FAILURES && !q.data.broken)) return null
  return (
    <AlertBar>
      <AlertRow href="/dashboard/settings#email" action="Open email settings">
        Emails aren&apos;t going out. Check your email settings.
      </AlertRow>
    </AlertBar>
  )
}
