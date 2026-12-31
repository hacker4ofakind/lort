"use client"

import { useQuery } from "@tanstack/react-query"
import { AlertBar, AlertRow } from "@/components/dashboard/alert-bar"
import { failedPosts, type FailedPost } from "@/lib/api"
import { pbAdmin } from "@/lib/pocketbase"
import { keys } from "@/lib/query"
import { dateTime } from "@/lib/time"

/** One line per scheduled post that didn't go out, on every dashboard page. */
export function FailedBanner() {
  const q = useQuery({
    queryKey: keys.failedPosts,
    queryFn: () => failedPosts(pbAdmin),
    refetchInterval: 60_000,
    refetchOnWindowFocus: true,
  })
  return <FailedList posts={q.data ?? []} />
}

export function FailedList({ posts }: { posts: FailedPost[] }) {
  if (posts.length === 0) return null
  return (
    <AlertBar>
      {posts.map((p) => (
        <AlertRow key={p.id} href={`/dashboard/changelog/${p.id}`} action="Open the post">
          “{p.title || "Untitled post"}” didn&apos;t go out at {dateTime(p.publishAt)}. It&apos;s back in drafts.
        </AlertRow>
      ))}
    </AlertBar>
  )
}
