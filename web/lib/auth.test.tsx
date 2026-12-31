import { act, render, screen } from "@testing-library/react"
import { afterEach, describe, expect, it, vi } from "vitest"
import { refreshUser, useUser } from "@/lib/auth"
import { pb } from "@/lib/pocketbase"
import { fakeToken, person, signIn } from "@/test/session"

// A token PocketBase's isValid accepts: a JWT whose exp is an hour away.
function token() {
  const part = (v: object) => btoa(JSON.stringify(v)).replace(/=+$/, "")
  return `${part({ alg: "HS256" })}.${part({ exp: Math.floor(Date.now() / 1000) + 3600 })}.sig`
}

let renders = 0
function Probe() {
  renders++
  const user = useUser()
  return <p>{user ? user.name : "signed out"}</p>
}

describe("useUser", () => {
  it("follows sign-in, rename and sign-out without a render loop", () => {
    renders = 0
    render(<Probe />)
    expect(screen.getByText("signed out")).toBeInTheDocument()

    act(() => pb.authStore.save(token(), { id: "u1", collectionName: "users", name: "Mara" } as never))
    expect(screen.getByText("Mara")).toBeInTheDocument()

    act(() => pb.authStore.save(pb.authStore.token, { id: "u1", collectionName: "users", name: "Mara K." } as never))
    expect(screen.getByText("Mara K.")).toBeInTheDocument()

    act(() => pb.authStore.clear())
    expect(screen.getByText("signed out")).toBeInTheDocument()
    expect(renders).toBeLessThan(10)
  })
})

describe("refreshUser", () => {
  afterEach(() => {
    vi.restoreAllMocks()
    pb.authStore.clear()
  })
  /** Starts a refresh whose answer arrives when the returned function is called. */
  const slow = () => {
    let answer = () => {}
    vi.spyOn(pb, "send").mockReturnValueOnce(
      new Promise((r) => (answer = () => r({ token: fakeToken({ late: true }), record: person({ name: "Late" }) }))) as never
    )
    return { done: refreshUser(), answer: () => answer() }
  }

  it("counts as fresh when another refresh for the same person got there first", async () => {
    signIn()
    const { done, answer } = slow()
    pb.authStore.save(fakeToken({ first: true }), person({ name: "First" }) as never)
    answer()
    expect(await done).toBe(true)
    expect(pb.authStore.record?.name).toBe("First")
  })

  it("never brings back a session that ended, or replaces someone else's", async () => {
    signIn()
    const out = slow()
    pb.authStore.clear()
    out.answer()
    expect(await out.done).toBe(false)
    expect(pb.authStore.isValid).toBe(false)

    signIn()
    const swapped = slow()
    pb.authStore.save(fakeToken({ other: true }), person({ id: "u2", name: "Tom" }) as never)
    swapped.answer()
    expect(await swapped.done).toBe(false)
    expect(pb.authStore.record?.name).toBe("Tom")
  })
})
