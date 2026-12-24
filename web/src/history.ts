import { useEffect, useMemo, useRef, useState } from "react"
import { ApiError, call, type Point } from "./api"
import { isUsableTime } from "./format"
import { type Poll, pollEvery } from "./poll"
import { drivePath } from "./route"
import type { Range } from "./series"

const historyEvery = 5 * 60_000 // milliseconds

export type Histories = {
  range: Range
  of(id: string): Poll<Point[]>
  busy: boolean // answers are still to come
  reload(): void // reads all of them again
}

type Answer = Omit<Poll<Point[]>, "reload">
type State = { key: string; answers: Map<string, Answer>; busy: boolean }

const nothing: Answer = { data: null, error: null, at: null }
const start = (key: string): State => ({ key, answers: new Map(), busy: true })

// useHistories reads the history of the drives, one after the other: the server
// serves only one at a time. It looks each minute for what is due, which is what
// failed and what is older than historyEvery. Another range or drive starts over.
export function useHistories(ids: string[], range: Range): Histories {
  const key = JSON.stringify([range, ...ids.toSorted()])
  const [state, setState] = useState<State>(() => start(key))
  const order = useRef(ids)
  useEffect(() => {
    order.current = ids
  })
  const read = useRef((_all: boolean) => {})

  useEffect(() => {
    const answers = new Map<string, Answer>()
    let timer: ReturnType<typeof setTimeout> | undefined
    let latest = 0
    let busy = false
    const show = () => setState({ key, answers: new Map(answers), busy })
    const due = (id: string) => {
      const { error, at } = answers.get(id) ?? nothing
      return error !== null || at === null || Date.now() - at.getTime() >= historyEvery
    }

    read.current = async (all) => {
      clearTimeout(timer)
      const mine = ++latest
      const wanted = order.current.filter((id) => all || due(id))
      busy = wanted.length > 0
      show()
      let lost: ApiError | null = null // concerns every drive, so the others are not asked
      for (const id of wanted) {
        let answer: Answer
        try {
          if (lost) throw lost
          const { points } = await call<{ points: Point[] }>("GET", `${drivePath(id)}/history?range=${range}`)
          const at = new Date()
          answer = { data: points.filter((p) => isUsableTime(p.taken_at, at)), error: null, at }
        } catch (e) {
          let error = e as ApiError
          // A gateway timeout, as the service itself can be reached.
          if (error.timedOut) error = new ApiError(504, "Riwayat belum selesai dibaca dalam batas waktu.", true)
          else if (error.status === 0 || error.status === 401) lost = error
          answer = { ...(answers.get(id) ?? nothing), error }
        }
        if (mine !== latest) return // a newer read or the end of this effect
        answers.set(id, answer)
        busy = id !== wanted.at(-1)
        show()
      }
      if (!document.hidden) timer = setTimeout(() => read.current(false), pollEvery)
    }
    const onVisibility = () => {
      if (document.hidden) clearTimeout(timer)
      else if (!busy) read.current(false)
    }

    read.current(false)
    document.addEventListener("visibilitychange", onVisibility)
    return () => {
      latest++
      clearTimeout(timer)
      document.removeEventListener("visibilitychange", onVisibility)
    }
  }, [key, range])

  return useMemo(() => {
    const { answers, busy } = state.key === key ? state : start(key)
    const again = () => read.current(false)
    return { range, busy, of: (id) => ({ ...(answers.get(id) ?? nothing), reload: again }), reload: () => read.current(true) }
  }, [state, key, range])
}
