import type { Point } from "./api"

export type Range = "24h" | "7d" | "30d" | "all"

const hour = 3_600_000 // milliseconds

// longestStep is the time between two readings above which something is missing.
function longestStep(times: number[]): number {
  const steps = times.slice(1).map((t, i) => t - times[i]!).sort((a, b) => a - b)
  const half = steps.length / 2
  const median = steps.length === 0 ? 0 : (steps[Math.ceil(half) - 1]! + steps[Math.floor(half)]!) / 2
  return Math.max(hour, 3 * median)
}

// toSeries gives what a chart draws: times in seconds, and values. null interrupts
// the line, for a reading without the value and between two readings too far apart.
export function toSeries(points: Point[], pick: (p: Point) => number | null): [number[], (number | null)[]] {
  const times = points.map((p) => Date.parse(p.taken_at))
  const longest = longestStep(times)
  const x: number[] = []
  const y: (number | null)[] = []
  points.forEach((p, i) => {
    const before = times[i - 1]
    if (before !== undefined && times[i]! - before > longest) {
      x.push((before + times[i]!) / 2000)
      y.push(null)
    }
    x.push(times[i]! / 1000)
    y.push(p.status === "ok" ? pick(p) : null)
  })
  return [x, y]
}

// Summary tells where in the series the values are.
export type Summary = { count: number; latest: number; lowest: number | null; highest: number }

// summary returns null if there is no value at all. A value that is partial may be
// lower than the true one, so it is never the lowest.
export function summary(y: (number | null)[], partial = (_i: number) => false): Summary | null {
  let found: Summary | null = null
  y.forEach((v, i) => {
    if (v === null) return
    const { count, lowest, highest } = found ?? { count: 0, lowest: null, highest: i }
    found = {
      count: count + 1,
      latest: i,
      lowest: !partial(i) && (lowest === null || v < y[lowest]!) ? i : lowest,
      highest: v > y[highest]! ? i : highest,
    }
  })
  return found
}

const pad = (n: number) => String(n).padStart(2, "0")
export const dayOf = (t: Date) => `${t.getFullYear()}-${pad(t.getMonth() + 1)}-${pad(t.getDate())}`

// days lists the days of the local calendar from the one of from to the one of to.
export function days(from: Date, to: Date): string[] {
  const out: string[] = []
  const last = dayOf(to)
  const t = new Date(from)
  t.setHours(12, 0, 0, 0) // every day has a noon, whatever its clocks do
  for (; dayOf(t) <= last; t.setDate(t.getDate() + 1)) out.push(dayOf(t))
  return out
}

// sinceDay is the day of the reading before, if the amount includes what was written
// in a gap over midnight.
export type Written = { day: string; bytes: number | null; sinceDay: string | null }

// writtenPerDay gives the bytes written on each day of the local calendar, from the
// first point to the last one. What the counter rose by between two readings counts
// for the day of the later one. null means that the amount is not known: there was no
// reading, none to compare with, or the counter fell.
export function writtenPerDay(points: Point[]): Written[] {
  if (points.length === 0) return []
  const longest = longestStep(points.map((p) => Date.parse(p.taken_at)))
  const found = new Map<string, Omit<Written, "day">>()
  let before: { at: Date; total: number } | null = null
  for (const p of points) {
    if (p.status !== "ok" || p.bytes_written === null) continue
    const now = { at: new Date(p.taken_at), total: p.bytes_written }
    if (before !== null) {
      const [from, to] = [dayOf(before.at), dayOf(now.at)]
      const gap = from !== to && now.at.getTime() - before.at.getTime() > longest
      const { bytes, sinceDay } = found.get(to) ?? { bytes: 0, sinceDay: gap ? from : null }
      const more = now.total - before.total
      found.set(to, bytes === null || more < 0 ? { bytes: null, sinceDay: null } : { bytes: bytes + more, sinceDay })
    }
    before = now
  }
  return days(new Date(points[0]!.taken_at), new Date(points.at(-1)!.taken_at)).map((day) => ({
    day,
    ...(found.get(day) ?? { bytes: null, sinceDay: null }),
  }))
}
