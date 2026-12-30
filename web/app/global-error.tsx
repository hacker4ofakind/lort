"use client"

import { useEffect } from "react"
import "./globals.css"
import { Button } from "@/components/ui/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty"

/**
 * The last resort, for a crash in the root layout itself. It replaces the layout, so it brings its
 * own html and body, and can't count on the owner's colours or fonts having loaded.
 */
export default function GlobalError({ error, retry }: { error: Error & { digest?: string }; retry: () => void }) {
  useEffect(() => {
    console.error(error)
  }, [error])

  return (
    <html lang="en">
      <body>
        <main className="px-4 pt-10 sm:px-10">
          <Empty>
            <EmptyHeader>
              <EmptyTitle>Something went wrong</EmptyTitle>
              <EmptyDescription>Nothing you did caused it. Try again, or reload the page if it keeps happening.</EmptyDescription>
            </EmptyHeader>
            <Button variant="secondary" onClick={() => retry()}>
              Try again
            </Button>
          </Empty>
        </main>
      </body>
    </html>
  )
}
