import { act, cleanup, renderHook, waitFor } from "@testing-library/react"
import { afterEach, expect, test, vi } from "vitest"
import { useHistories } from "./history"
import type { Range } from "./series"
import { api, drive, point } from "./testdata"

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test("not even one render has the points of another range or drive", async () => {
  const histories = { a: [point({ taken_at: "2026-12-20T00:00:00Z" })], b: [] }
  api({ drives: [drive({ id: "a" }), drive({ id: "b" })], histories })
  const seen: unknown[] = []
  const { rerender } = renderHook(
    ({ id, range }: { id: string; range: Range }) => {
      seen.push([id, range, useHistories([id], range).of(id).data?.length])
    },
    { initialProps: { id: "a", range: "7d" } },
  )
  await waitFor(() => expect(seen.at(-1)).toEqual(["a", "7d", 1]))
  for (const [id, range, points] of [["a", "30d", 1], ["b", "30d", 0]] as const) {
    seen.length = 0
    await act(async () => rerender({ id, range }))
    expect(seen[0]).toEqual([id, range, undefined])
    await waitFor(() => expect(seen.at(-1)).toEqual([id, range, points]))
  }
})
