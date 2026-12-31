import { act } from "react"
import { hydrateRoot } from "react-dom/client"
import { renderToString } from "react-dom/server"
import { expect, it, vi } from "vitest"
import { useHydrated } from "@/lib/use-hydrated"

const Count = ({ count }: { count?: number }) => <p>{useHydrated() && count !== undefined ? count : "loading"}</p>

it("matches the server's skeleton even when the answer is already there, then shows it", async () => {
  const box = document.createElement("div")
  box.innerHTML = renderToString(<Count />)
  expect(box).toHaveTextContent("loading")
  const onRecoverableError = vi.fn()
  await act(async () => void hydrateRoot(box, <Count count={3} />, { onRecoverableError }))
  expect(box).toHaveTextContent("3")
  expect(onRecoverableError).not.toHaveBeenCalled()
})
