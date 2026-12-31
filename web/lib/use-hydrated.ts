import { useSyncExternalStore } from "react"

const never = () => () => {}

/**
 * False on the server and while React hydrates its HTML, then true. For a query the dashboard shell
 * also runs: a page inside <Suspense> hydrates later, when the answer may already be cached, and
 * would no longer match the skeleton the server rendered.
 */
export function useHydrated(): boolean {
  return useSyncExternalStore(never, () => true, () => false)
}
