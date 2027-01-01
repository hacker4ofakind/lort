import { createRef } from "react"
import { act, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import Image from "@tiptap/extension-image"
import { Markdown } from "@tiptap/markdown"
import { Editor } from "@tiptap/react"
import StarterKit from "@tiptap/starter-kit"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { describe, expect, it, vi } from "vitest"
import { LINK_ERROR, linkAllowed } from "@/components/dashboard/changelog/editor/format-menu"
import { dropForeignImages, imageProblem } from "@/components/dashboard/changelog/editor/images"
import {
  completionLabel,
  completionTitles,
  publishedMessage,
  PublishMenu,
  publishSentence,
  type PublishMenuProps,
} from "@/components/dashboard/changelog/editor/publish-menu"
import { BLOCKS, filterBlocks, SlashMenu, type SlashMenuHandle } from "@/components/dashboard/changelog/editor/slash-menu"
import { SlugField } from "@/components/dashboard/changelog/editor/slug-field"
import type { PostAudience, RequestItem } from "@/lib/api"

// cmdk measures its list and scrolls to the active item; jsdom has neither.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver
Element.prototype.scrollIntoView ??= () => {}

describe("SlugField", () => {
  it("sends nothing when tabbed through, and the cleaned value when edited", async () => {
    const onCommit = vi.fn()
    render(
      <>
        <SlugField slug="dark-mode" fixed={false} editable onCommit={onCommit} />
        <button>after</button>
      </>
    )
    const field = screen.getByRole("textbox", { name: "Post address" })
    await userEvent.click(field)
    await userEvent.tab()
    expect(onCommit).not.toHaveBeenCalled()

    await userEvent.clear(field)
    await userEvent.type(field, "Dark Mode Launch!")
    expect(field).toHaveValue("dark-mode-launch")
    await userEvent.tab()
    expect(onCommit).toHaveBeenCalledWith("dark-mode-launch")
  })

  it("sends an empty address to hand it back to the title", async () => {
    const onCommit = vi.fn()
    render(<SlugField slug="dark-mode-launch" fixed={false} editable onCommit={onCommit} />)
    await userEvent.clear(screen.getByRole("textbox", { name: "Post address" }))
    await userEvent.tab()
    expect(onCommit).toHaveBeenCalledWith("")
  })

  it("is disabled once published, with the note on a help icon, and shows server errors", () => {
    const { rerender } = render(<SlugField slug="dark-mode" fixed editable onCommit={vi.fn()} />)
    expect(screen.getByRole("textbox", { name: "Post address" })).toBeDisabled()
    expect(screen.getByRole("button", { name: "The address is fixed once a post has been published." })).toBeInTheDocument()
    expect(screen.queryByText("The address is fixed once a post has been published.")).toBeNull()
    rerender(<SlugField slug="dark-mode" fixed={false} editable error="Another post already uses this address." onCommit={vi.fn()} />)
    expect(screen.getByRole("textbox", { name: "Post address" })).toHaveAccessibleDescription("Another post already uses this address.")
  })
})

describe("slash menu", () => {
  it("filters by the typed query", () => {
    expect(filterBlocks("").map((b) => b.title)).toEqual(BLOCKS.map((b) => b.title))
    expect(filterBlocks("bul").map((b) => b.title)).toEqual(["Bulleted list"])
    expect(filterBlocks("li").map((b) => b.title)).toEqual(["Bulleted list", "Numbered list"])
    expect(filterBlocks("zz")).toEqual([])
  })

  it("moves with the arrow keys and picks with Enter", () => {
    const command = vi.fn()
    const ref = createRef<SlashMenuHandle>()
    render(<SlashMenu ref={ref} items={BLOCKS} command={command} />)
    expect(screen.getByRole("listbox", { name: "Insert a block" })).toBeInTheDocument()
    act(() => {
      ref.current!.onKeyDown(new KeyboardEvent("keydown", { key: "ArrowDown" }))
      ref.current!.onKeyDown(new KeyboardEvent("keydown", { key: "ArrowDown" }))
    })
    act(() => {
      ref.current!.onKeyDown(new KeyboardEvent("keydown", { key: "Enter" }))
    })
    expect(command).toHaveBeenCalledWith(BLOCKS[2])
    expect(BLOCKS[2].title).toBe("Numbered list")
    expect(ref.current!.onKeyDown(new KeyboardEvent("keydown", { key: "Escape" }))).toBe(false)
  })

  it("inserts the picked block into the editor", () => {
    const editor = new Editor({ extensions: [StarterKit, Markdown], content: "/", contentType: "markdown" })
    const range = { from: 1, to: 2 }
    BLOCKS.find((b) => b.id === "numbers")!.run(editor, range, { onImage: vi.fn() })
    expect(editor.getMarkdown().trim()).toBe("1.")
    const onImage = vi.fn()
    editor.commands.setContent("/", { contentType: "markdown" })
    BLOCKS.find((b) => b.id === "image")!.run(editor, range, { onImage })
    expect(onImage).toHaveBeenCalled()
    editor.destroy()
  })
})

describe("formatting", () => {
  const make = (md: string) =>
    new Editor({ extensions: [StarterKit, Image.configure({ allowBase64: false }), Markdown], content: md, contentType: "markdown" })

  it("toggles bold and italic", () => {
    const editor = make("Dark mode")
    editor.commands.setTextSelection({ from: 1, to: 5 })
    editor.commands.toggleBold()
    editor.commands.setTextSelection({ from: 6, to: 10 })
    editor.commands.toggleItalic()
    expect(editor.getMarkdown().trim()).toBe("**Dark** *mode*")
    editor.destroy()
  })

  it("refuses javascript: links", () => {
    expect(linkAllowed("https://example.com")).toBe(true)
    expect(linkAllowed("mailto:hi@example.com")).toBe(true)
    expect(linkAllowed("/roadmap")).toBe(true)
    expect(linkAllowed("javascript:alert(1)")).toBe(false)
    expect(linkAllowed("//evil.example")).toBe(false)
    expect(LINK_ERROR).toBe("Use a web address, like https://example.com.")
  })

  it("saves alt text as markdown", () => {
    const editor = make("![](/api/files/changelogs/p1/a.png)")
    let pos = 0
    editor.state.doc.descendants((n, p) => {
      if (n.type.name === "image") pos = p
    })
    editor.commands.setNodeSelection(pos)
    editor.chain().updateAttributes("image", { alt: "Dark theme screenshot" }).run()
    expect(editor.getMarkdown().trim()).toBe("![Dark theme screenshot](/api/files/changelogs/p1/a.png)")
    editor.destroy()
  })

  it("drops pasted images that aren't the post's own files", () => {
    const editor = make("![](/api/files/changelogs/p1/a.png)\n\n![](https://evil.example/x.png)")
    const slice = editor.state.doc.slice(0, editor.state.doc.content.size)
    const clean = dropForeignImages(slice, "p1")
    const srcs: string[] = []
    clean.content.descendants((n) => {
      if (n.type.name === "image") srcs.push(n.attrs.src)
    })
    expect(srcs).toEqual(["/api/files/changelogs/p1/a.png"])
    editor.destroy()
  })

  it("checks image type and size", () => {
    expect(imageProblem(new File(["x"], "a.png", { type: "image/png" }))).toBeNull()
    expect(imageProblem(new File(["x"], "a.svg", { type: "image/svg+xml" }))).toBe("Images must be PNG, JPEG, WebP or GIF.")
    const big = new File([new Uint8Array(5 * 1024 * 1024 + 1)], "big.png", { type: "image/png" })
    expect(imageProblem(big)).toBe("That image is over 5 MB.")
  })
})

const req = (id: string, title: string, status: RequestItem["status"]) => ({ id, title, status }) as RequestItem

function renderMenu(over: Partial<PublishMenuProps> = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const props: PublishMenuProps = {
    postId: "p1",
    slug: "dark-mode",
    state: "draft",
    publishAt: null,
    attached: [],
    completeAttached: false,
    onCompleteChange: vi.fn(),
    disabled: false,
    onPublishNow: vi.fn(),
    onSchedule: vi.fn(),
    onUnschedule: vi.fn(),
    now: () => new Date(2026, 9, 22, 12, 0),
    ...over,
  }
  render(<PublishMenu {...props} />, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  return props
}

const nobody: PostAudience = { people: 0, rest: false, emailedAt: null, shipped: 0, shippedIfCompleted: 0 }
const emailedAt = new Date(new Date().getFullYear(), 9, 21, 12).toISOString()

describe("publishSentence", () => {
  it.each<[string, Partial<PostAudience>, boolean]>([
    ["Goes live and emails 412 verified subscribers.", { people: 412, shippedIfCompleted: 3 }, false],
    ["Goes live and emails 1 verified subscriber.", { people: 1 }, true],
    ["Goes live and emails 412 verified subscribers, and 3 more about what shipped.", { people: 412, shippedIfCompleted: 3 }, true],
    ["Goes live and emails 412 verified subscribers, and 2 more about what shipped.", { people: 412, shipped: 2, shippedIfCompleted: 3 }, false],
    ["Goes live and emails the 300 people who haven't had it yet.", { people: 300, rest: true, emailedAt }, false],
    ["Goes live and emails the 1 person who hasn't had it yet.", { people: 1, rest: true, emailedAt }, false],
    ["Goes live and emails the 300 people who haven't had it yet, and 3 more about what shipped.", { people: 300, rest: true, emailedAt, shippedIfCompleted: 3 }, true],
    ["Goes live and emails 5 people about what shipped.", { rest: true, emailedAt, shippedIfCompleted: 5 }, true],
    ["Goes live and emails 1 person about what shipped.", { shipped: 1 }, false],
    ["Goes live. Everyone was already emailed on 21 Oct.", { rest: true, emailedAt, shippedIfCompleted: 5 }, false],
    ["Goes live on the changelog straight away.", {}, true],
    ["Goes live on the changelog straight away.", { emailedAt }, false], // over a week ago, and no one to send to
  ])("%s", (sentence, a, completing) => {
    expect(publishSentence({ ...nobody, ...a }, completing)).toBe(sentence)
  })
})

describe("publishedMessage", () => {
  it("counts people, and only says when while nothing holds the emails up", () => {
    expect(publishedMessage({ completed: 0, people: 0 }, false)).toBe("Published. It's live on the changelog.")
    expect(publishedMessage({ completed: 0, people: 412 }, false)).toBe("Published. 412 people get it by email in a minute.")
    expect(publishedMessage({ completed: 0, people: 1 }, true)).toBe("Published. 1 person gets it by email.")
    expect(publishedMessage({ completed: 2, people: 0 }, false)).toBe("Published, and 2 requests marked as completed.")
    expect(publishedMessage({ completed: 1, people: 1 }, false)).toBe(
      "Published, and 1 request marked as completed. 1 person gets an email in a minute."
    )
    expect(publishedMessage({ completed: 2, people: 61 }, true)).toBe("Published, and 2 requests marked as completed. 61 people get an email.")
  })
})

describe("PublishMenu", () => {
  it("counts first, each time it opens, and can't publish until it has", async () => {
    let answer: (a: PostAudience) => void = () => {}
    const loadAudience = vi.fn(() => new Promise<PostAudience>((r) => (answer = r)))
    const p = renderMenu({ loadAudience })
    expect(loadAudience).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    const now = () => screen.getByRole("button", { name: /Publish now/ })
    expect(now()).toHaveAttribute("aria-disabled", "true")
    expect(screen.queryByText(/Goes live (on|and)/)).toBeNull()
    await userEvent.click(now())
    expect(p.onPublishNow).not.toHaveBeenCalled()
    await act(async () => answer({ ...nobody, people: 412 }))
    expect(await screen.findByText("Goes live and emails 412 verified subscribers.")).toBeInTheDocument()
    expect(now()).not.toHaveAttribute("aria-disabled")

    await userEvent.keyboard("{Escape}")
    await waitFor(() => expect(screen.queryByText(/Publish now/)).toBeNull())
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    expect(loadAudience).toHaveBeenCalledTimes(2)
    expect(screen.queryByText(/412/)).toBeNull() // never the old count
    await act(async () => answer({ ...nobody, people: 1 }))
    expect(await screen.findByText("Goes live and emails 1 verified subscriber.")).toBeInTheDocument()
    await userEvent.click(now())
    expect(p.onPublishNow).toHaveBeenCalledTimes(1)
  })

  it("can publish without a count when it didn't load", async () => {
    const p = renderMenu({ loadAudience: () => Promise.reject(new Error("no")) })
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    expect(await screen.findByText("Goes live and emails your subscribers.")).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: /Publish now/ }))
    expect(p.onPublishNow).toHaveBeenCalled()
  })

  it("names the address and publishes now", async () => {
    const p = renderMenu()
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    expect(await screen.findByText("/changelog/dark-mode")).toBeInTheDocument()
    expect(screen.getByText("Goes live on the changelog straight away.")).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: /Publish now/ }))
    expect(p.onPublishNow).toHaveBeenCalled()
  })

  it("schedules for tomorrow at 09:00, and refuses an empty or past time", async () => {
    const p = renderMenu()
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    await userEvent.click(await screen.findByRole("button", { name: /Schedule…/ }))
    expect(screen.getByText(/Times are in your time zone/)).toBeInTheDocument()
    const hour = screen.getByRole("textbox", { name: "Hour" })
    const minute = screen.getByRole("textbox", { name: "Minute" })
    expect(hour).toHaveValue("09")
    await userEvent.clear(hour)
    expect(screen.getByRole("button", { name: /Schedule for 23 Oct/ })).toBeDisabled()
    expect(screen.getByText("Pick a time.")).toBeInTheDocument()

    await userEvent.type(hour, "09")
    expect(minute).toHaveFocus() // two digits move on to the minutes
    await userEvent.click(screen.getByRole("button", { name: "Schedule for 23 Oct" }))
    const at = (p.onSchedule as ReturnType<typeof vi.fn>).mock.calls[0][0] as Date
    expect([at.getDate(), at.getHours(), at.getMinutes()]).toEqual([23, 9, 0])
  })

  it("picks a day with the keyboard, and keeps the focus there", async () => {
    renderMenu()
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    await userEvent.click(await screen.findByRole("button", { name: /Schedule…/ }))
    const day = (name: RegExp) => screen.getByRole("button", { name })
    act(() => day(/^23 October 2026/).focus())
    await userEvent.keyboard("{Enter}") // the day that is selected already
    expect(day(/^23 October 2026/)).toHaveFocus()
    await userEvent.keyboard("{ArrowRight}{ArrowDown}")
    expect(day(/^31 October 2026/)).toHaveFocus()
    await userEvent.keyboard("{Enter}")
    expect(day(/^31 October 2026, selected/)).toHaveFocus()
    expect(screen.getByRole("button", { name: "Schedule for 31 Oct" })).toBeEnabled()
    await userEvent.keyboard("{ArrowRight}") // on into the next month
    expect(day(/^1 November 2026/)).toHaveFocus()
  })

  it("steps the time with the arrow keys, wrapping, and refuses an impossible hour", async () => {
    renderMenu()
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    await userEvent.click(await screen.findByRole("button", { name: /Schedule…/ }))
    const hour = screen.getByRole("textbox", { name: "Hour" })
    await userEvent.click(hour)
    await userEvent.keyboard("{ArrowUp}")
    expect(hour).toHaveValue("10")
    const minute = screen.getByRole("textbox", { name: "Minute" })
    await userEvent.click(minute)
    await userEvent.keyboard("{ArrowDown}")
    expect(minute).toHaveValue("59")
    await userEvent.clear(hour)
    await userEvent.type(hour, "25")
    expect(screen.getByRole("button", { name: /Schedule for 23 Oct/ })).toBeDisabled()
  })

  it("disables a past time today", async () => {
    renderMenu()
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    await userEvent.click(await screen.findByRole("button", { name: /Schedule…/ }))
    await userEvent.click(screen.getByRole("button", { name: /^22 October 2026/ }))
    expect(screen.getByRole("button", { name: "Schedule for 22 Oct" })).toBeDisabled()
    expect(screen.getByText("Pick a time in the future.")).toBeInTheDocument()
  })

  it("offers the completion box only with completable requests, unchecked, naming them", async () => {
    renderMenu({ attached: [req("a", "Done one", "completed")] })
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    await screen.findByText("/changelog/dark-mode")
    expect(screen.queryByRole("checkbox")).toBeNull()
  })

  it("shows the singular and plural copy and the titles that change", async () => {
    expect(completionLabel(1)).toBe("Also mark the attached request as Completed when it goes live")
    expect(completionLabel(2)).toBe("Also mark the 2 attached requests as Completed when it goes live")
    const many = ["A one", "B two", "C three", "D four", "E five"].map((t, i) => req(String(i), t, "planned"))
    expect(completionTitles(many)).toBe("A one, B two, C three and 2 more")
    const onCompleteChange = vi.fn()
    renderMenu({ attached: [req("a", "Dark mode", "planned"), req("b", "Faster search", "reviewing"), req("c", "Old", "closed")], onCompleteChange })
    await userEvent.click(screen.getByRole("button", { name: "Publish" }))
    const box = await screen.findByRole("checkbox", { name: "Also mark the 2 attached requests as Completed when it goes live" })
    expect(box).not.toBeChecked()
    expect(screen.getByText("Dark mode, Faster search")).toBeInTheDocument()
    await userEvent.click(box)
    expect(onCompleteChange).toHaveBeenCalledWith(true)
  })

  it("reads Scheduled with Change the time and Unschedule", async () => {
    const p = renderMenu({ state: "scheduled", publishAt: new Date(2026, 9, 23, 9, 0).toISOString() })
    await userEvent.click(screen.getByRole("button", { name: /Scheduled · 23 Oct, 09:00/ }))
    expect(await screen.findByRole("button", { name: /Change the time…/ })).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: /Unschedule/ }))
    expect(p.onUnschedule).toHaveBeenCalled()
  })
})
