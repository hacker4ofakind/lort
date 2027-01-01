import { act, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { ClientResponseError } from "pocketbase"
import { beforeEach, describe, expect, it, vi } from "vitest"
import { AuthForm } from "@/components/board/auth-form"
import { ChangelogList } from "@/components/board/changelog/changelog-list"
import { PublicRequest } from "@/components/board/public-request"
import { Dialog, DialogContent } from "@/components/ui/dialog"
import { DEFAULT_CONFIG } from "@/lib/config"
import { pb } from "@/lib/pocketbase"
import { signIn } from "@/test/session"

const { config, getRequest, gate } = vi.hoisted(() => ({
  config: { email: true },
  getRequest: vi.fn(),
  gate: { then: undefined as (() => void) | undefined },
}))
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn() }),
  usePathname: () => "/changelog",
  useSearchParams: () => new URLSearchParams(),
}))
vi.mock("@/app/providers", () => ({
  useConfig: () => ({ ...DEFAULT_CONFIG, appName: "Driftnote", features: { ...DEFAULT_CONFIG.features, email: config.email } }),
}))
vi.mock("@/components/board/auth-gate", () => ({ useRequireUser: () => (then?: () => void) => void (gate.then = then) }))
vi.mock("@/components/request/request-view", () => ({ RequestView: ({ request }: { request: { title: string } }) => <h1>{request.title}</h1> }))
vi.mock("@/components/request/use-comments", () => ({ useComments: () => ({ post: vi.fn(), remove: vi.fn() }) }))
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/api")>()),
  getRequest: () => getRequest(),
  listPosts: async () => ({ items: [], page: 1, perPage: 20, totalItems: 0 }),
}))

const show = (ui: React.ReactNode) =>
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{ui}</QueryClientProvider>)

beforeEach(() => {
  config.email = true
  pb.authStore.clear()
  getRequest.mockReset().mockRejectedValue(new ClientResponseError({ status: 404 }))
})

describe("a request that isn't there", () => {
  it("offers Sign in when signed out, and loads afterwards", async () => {
    show(<PublicRequest id="r1" />)
    expect(await screen.findByText(/If it's yours, sign in to see it\./)).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }))
    getRequest.mockResolvedValue({ id: "r1", title: "Dark mode", author: { id: "u1", name: "" }, board: { id: "b", name: "Features" }, tags: [], status: "completed", public: true })
    act(() => {
      signIn()
      gate.then?.()
    })
    expect(await screen.findByRole("heading", { name: "Dark mode" })).toBeInTheDocument()
  })

  it("is as before when signed in, and for other failures", async () => {
    signIn()
    const view = show(<PublicRequest id="r1" />)
    expect(await screen.findByText("That idea isn't here")).toBeInTheDocument()
    expect(screen.queryByText(/sign in/i)).toBeNull()
    view.unmount()
    pb.authStore.clear()
    getRequest.mockRejectedValue(new ClientResponseError({ status: 500 }))
    show(<PublicRequest id="r1" />)
    expect(await screen.findByRole("button", { name: "Try again" })).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Sign in" })).toBeNull()
  })
})

describe("what the board says about emails", () => {
  const signUp = () => show(<Dialog open><DialogContent><AuthForm /></DialogContent></Dialog>)

  it("mentions them when email is on", async () => {
    signUp()
    expect(screen.getByText("Suggest ideas, stick dots on the ones you want and hear when Driftnote adds them.")).toBeInTheDocument()
    show(<ChangelogList />)
    expect(screen.getByText("Everything the team shipped, newest first. Sign in with a verified email to get these in your inbox.")).toBeInTheDocument()
  })

  it("doesn't when it's off", async () => {
    config.email = false
    signUp()
    expect(screen.getByText("Suggest ideas and stick dots on the ones you want.")).toBeInTheDocument()
    show(<ChangelogList />)
    expect(screen.getByText("Everything the team shipped, newest first.")).toBeInTheDocument()
  })
})
