"use client"

import { useEffect } from "react"
import { Button } from "@/components/ui/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty"

/**
 * What a page shows when it crashes while rendering. The error itself goes to the console for
 * whoever runs the board; the visitor gets a sentence and a way to try again.
 */
export default function ErrorPage({ error, retry }: { error: Error & { digest?: string }; retry: () => void }) {
  useEffect(() => {
    console.error(error)
  }, [error])

  return (
    <main className="px-4 pt-10 sm:px-10">
      <Empty>
        <EmptyHeader>
          <EmptyTitle>This page hit a problem</EmptyTitle>
          <EmptyDescription>Nothing you did caused it. Try again, or reload the page if it keeps happening.</EmptyDescription>
        </EmptyHeader>
        <Button variant="secondary" onClick={() => retry()}>
          Try again
        </Button>
      </Empty>
    </main>
  )
}
