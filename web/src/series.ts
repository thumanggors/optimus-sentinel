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

export type Summary = { latest: number; at: number; lowest: number; highest: number } // at: the x of latest

// summary returns null if there is no value at all.
export function summary(x: number[], y: (number | null)[]): Summary | null {
  let found: Summary | null = null
  y.forEach((v, i) => {
    if (v === null) return
    found = { latest: v, at: x[i]!, lowest: Math.min(v, found?.lowest ?? v), highest: Math.max(v, found?.highest ?? v) }
  })
  return found
}

const pad = (n: number) => String(n).padStart(2, "0")
const dayOf = (t: Date) => `${t.getFullYear()}-${pad(t.getMonth() + 1)}-${pad(t.getDate())}`

// Between two readings further apart than this, writes are not assigned to a day.
// It lets readings of every 6 hours pass, even if one is a bit late.
const longestOverMidnight = 6.5 * hour

// writtenPerDay gives the bytes written on each day of the local calendar, from the
// first point to the last one. What the counter rose by over midnight counts for the
// later day, so a day is what was written since the last reading of the day before.
// null means that the amount is not known: there was no reading to compare with, the
// counter fell, or it rose in a gap over midnight, which may belong to either day.
export function writtenPerDay(points: Point[]): { day: string; bytes: number | null }[] {
  if (points.length === 0) return []
  const days = new Map<string, number | null>()
  const unknown = new Set<string>()

  const read = points.filter((p) => p.status === "ok" && p.bytes_written !== null)
  const times = read.map((p) => new Date(p.taken_at))
  const longest = Math.min(longestStep(times.map(Number)), longestOverMidnight)
  for (let i = 1; i < read.length; i++) {
    const [from, to] = [dayOf(times[i - 1]!), dayOf(times[i]!)]
    const bytes = read[i]!.bytes_written! - read[i - 1]!.bytes_written!
    const gap = from !== to && Number(times[i]) - Number(times[i - 1]) > longest
    if (bytes < 0 || (gap && bytes > 0)) {
      unknown.add(to)
      if (gap) unknown.add(from)
    }
    days.set(to, (days.get(to) ?? 0) + bytes)
  }

  const out: { day: string; bytes: number | null }[] = []
  const last = dayOf(new Date(points.at(-1)!.taken_at))
  const t = new Date(points[0]!.taken_at)
  t.setHours(12, 0, 0, 0) // every day has a noon, whatever its clocks do
  for (; dayOf(t) <= last; t.setDate(t.getDate() + 1)) {
    const day = dayOf(t)
    out.push({ day, bytes: unknown.has(day) ? null : (days.get(day) ?? null) })
  }
  return out
}
