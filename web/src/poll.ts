import { useCallback, useEffect, useRef, useState } from "react"
import { type ApiError, call } from "./api"

export const pollEvery = 60_000 // milliseconds, for all pages

export type Poll<T> = {
  data: T | null // of the last answer that was no error
  error: ApiError | null // of the last answer
  at: Date | null // when data was received
  reload(): void
}

type State<T> = Omit<Poll<T>, "reload"> & { key: string }

const nothing = { data: null, error: null, at: null }

// usePoll reads path now, and again everyMs after each answer. It rests while the
// tab is hidden.
export function usePoll<T>(path: string, everyMs: number): Poll<T> {
  return usePolling<T>(path, () => call<T>("GET", path), everyMs)
}

// usePolling is usePoll for anything that load reads. Another key starts over.
// load may throw only ApiError.
export function usePolling<T>(key: string, load: () => Promise<T>, everyMs: number): Poll<T> {
  const [state, setState] = useState<State<T>>({ ...nothing, key })
  const newestLoad = useRef(load)
  useEffect(() => {
    newestLoad.current = load
  })
  const run = useRef(() => {})

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined
    let latest = 0
    let waiting = false

    run.current = () => {
      clearTimeout(timer)
      const mine = ++latest
      waiting = true
      const settle = (update: (old: State<T>) => State<T>) => {
        if (mine !== latest) return // a newer request or the end of this effect
        waiting = false
        setState((old) => update(old.key === key ? old : { ...nothing, key }))
        if (!document.hidden) timer = setTimeout(run.current, everyMs)
      }
      newestLoad.current().then(
        (data) => settle(() => ({ key, data, error: null, at: new Date() })),
        (error: ApiError) => settle((old) => ({ ...old, error })),
      )
    }
    const onVisibility = () => {
      if (document.hidden) clearTimeout(timer)
      else if (!waiting) run.current()
    }

    run.current()
    document.addEventListener("visibilitychange", onVisibility)
    return () => {
      latest++
      clearTimeout(timer)
      document.removeEventListener("visibilitychange", onVisibility)
    }
  }, [key, everyMs])

  const reload = useCallback(() => run.current(), [])
  const { data, error, at } = state.key === key ? state : nothing
  return { data, error, at, reload }
}
