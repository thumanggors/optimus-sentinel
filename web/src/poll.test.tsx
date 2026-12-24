import { act, cleanup, renderHook } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { usePoll } from "./poll"

let hidden = false
let answer: (path: string) => Promise<Response>
const fetch = vi.fn((path: string) => answer(path))
const json = (body: unknown) => new Response(JSON.stringify(body))

beforeEach(() => {
  vi.useFakeTimers()
  hidden = false
  vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden)
  fetch.mockClear()
  vi.stubGlobal("fetch", fetch)
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

async function show(visible: boolean) {
  hidden = !visible
  await act(async () => void document.dispatchEvent(new Event("visibilitychange")))
}

test("it polls, and keeps the old data when that fails", async () => {
  answer = async () => json({ n: 1 })
  const { result } = renderHook(() => usePoll<{ n: number }>("/api/x", 60_000))
  expect(result.current).toMatchObject({ data: null, error: null })
  await pass(0)
  expect(result.current).toMatchObject({ data: { n: 1 }, error: null })
  const at = result.current.at

  answer = () => Promise.reject(new TypeError("Failed to fetch"))
  await pass(59_999)
  expect(fetch).toHaveBeenCalledTimes(1)
  await pass(1)
  expect(result.current).toMatchObject({ data: { n: 1 }, error: { status: 0 }, at })

  answer = async () => json({ n: 2 })
  await pass(60_000)
  expect(result.current).toMatchObject({ data: { n: 2 }, error: null })
})

test("it stops while the tab is hidden and catches up when it is shown", async () => {
  answer = async () => json({})
  renderHook(() => usePoll("/api/x", 60_000))
  await pass(0)
  await show(false)
  await pass(600_000)
  expect(fetch).toHaveBeenCalledTimes(1)
  await show(true)
  expect(fetch).toHaveBeenCalledTimes(2)
  await pass(60_000)
  expect(fetch).toHaveBeenCalledTimes(3)
})

test("hiding the tab during a request starts no timer", async () => {
  let release!: () => void
  answer = () => new Promise((done) => (release = () => done(json({ n: 1 }))))
  const { result } = renderHook(() => usePoll("/api/x", 60_000))
  await show(false)
  release()
  await pass(600_000)
  expect(result.current.data).toEqual({ n: 1 })
  expect(fetch).toHaveBeenCalledTimes(1)
})

test("reload asks at once, and an older answer does not replace a newer one", async () => {
  const releases: ((n: number) => void)[] = []
  answer = () => new Promise((done) => releases.push((n) => done(json({ n }))))
  const { result } = renderHook(() => usePoll("/api/x", 60_000))
  await act(async () => result.current.reload())
  expect(fetch).toHaveBeenCalledTimes(2)
  releases[1]!(2)
  await pass(0)
  releases[0]!(1)
  await pass(0)
  expect(result.current.data).toEqual({ n: 2 })
  await pass(60_000)
  expect(fetch).toHaveBeenCalledTimes(3) // one timer, not two
})

test("another path starts without the data of the one before", async () => {
  answer = async (path) => json({ path })
  const { result, rerender } = renderHook(({ path }) => usePoll(path, 60_000), { initialProps: { path: "/api/a" } })
  await pass(0)
  rerender({ path: "/api/b" })
  expect(result.current.data).toBeNull()
  await pass(0)
  expect(result.current.data).toEqual({ path: "/api/b" })
})

test("it ends with the component", async () => {
  answer = async () => json({})
  const { unmount } = renderHook(() => usePoll("/api/x", 60_000))
  await pass(0)
  unmount()
  await show(true)
  await pass(600_000)
  expect(fetch).toHaveBeenCalledTimes(1)
})
