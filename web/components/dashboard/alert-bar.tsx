import type { ReactNode } from "react"
import Link from "next/link"
import { IconAlertTriangle } from "@tabler/icons-react"

/** The strip above a dashboard page that says something needs the team, one AlertRow per problem. */
export function AlertBar({ children }: { children: ReactNode }) {
  return (
    <div role="status" className="border-b bg-surface-2 px-4 py-2.5 sm:px-10">
      <ul className="mx-auto flex max-w-[1060px] flex-col gap-1.5">{children}</ul>
    </div>
  )
}

export function AlertRow({ href, action, children }: { href: string; action: string; children: ReactNode }) {
  return (
    <li className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-label font-normal">
      <IconAlertTriangle className="size-4 shrink-0 text-danger" aria-hidden />
      <span className="min-w-0 flex-1">{children}</span>
      <Link href={href} className="font-semibold text-primary-text underline underline-offset-[3px]">
        {action}
      </Link>
    </li>
  )
}
