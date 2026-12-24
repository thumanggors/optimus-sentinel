import { useRef } from "react"
import { type ApiError, call, type DriveDetail } from "./api"
import { pollEvery, type Poll, usePolling } from "./poll"
import { drivePath } from "./route"

// failed: the last request failed, and data, if any, is from an earlier one.
export type Detail = { data: DriveDetail | null; failed: boolean }
export type Details = Map<string, Detail>

// useDetails reads the details of several drives. It has an error only when not one
// of them can be read.
export function useDetails(ids: string[]): Poll<Details> {
  const known = useRef(new Map<string, DriveDetail>())
  const sorted = ids.toSorted()
  return usePolling<Details>(JSON.stringify(sorted), () => readDetails(sorted, known.current), pollEvery)
}

// readDetails also keeps the details it gets in known, for when a later request fails.
async function readDetails(ids: string[], known: Map<string, DriveDetail>): Promise<Details> {
  const answers = await Promise.allSettled(ids.map((id) => call<DriveDetail>("GET", drivePath(id))))
  const failures = answers.filter((a) => a.status === "rejected")
  if (ids.length > 0 && failures.length === ids.length) throw failures[0]!.reason as ApiError
  return new Map(
    answers.map((a, i) => {
      const id = ids[i]!
      if (a.status === "fulfilled") known.set(id, a.value)
      return [id, { data: known.get(id) ?? null, failed: a.status === "rejected" }]
    }),
  )
}
