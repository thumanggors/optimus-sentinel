import { useMemo } from "react"
import type { Point } from "../api"
import { bytes, dateText } from "../format"
import { dayOf, days, type Range, toSeries, writtenPerDay } from "../series"
import { type Bar, Chart, type Limit } from "./Chart"

const hour = 3600 // seconds
const lengths: Record<Range, number> = { "24h": 24 * hour, "7d": 7 * 24 * hour, "30d": 30 * 24 * hour, all: 0 }

export type Read = { points: Point[]; range: Range; at: Date } // at: when the points were received

type Props = Read & {
  name: string // of the metric, to say that it is missing
  pick(p: Point): number | null // must stay the same function
  format(v: number): string
  limits?: Limit[]
}

// covered gives the seconds that a chart is about.
function covered(range: Range, at: Date, first: number, last: number): [from: number, to: number] {
  const to = Math.max(at.getTime() / 1000, last)
  return [range === "all" ? Math.min(first, to - hour) : to - lengths[range], to]
}

// HistoryChart shows one metric over the whole range, so that a drive which has not
// been read lately has an empty end instead of a line up to the edge.
export function HistoryChart({ points, range, at, name, pick, format, limits }: Props) {
  const [x, y] = useMemo(() => toSeries(points, pick), [points, pick])
  const missing = whyMissing(points, pick, name)
  if (missing) return <p className="dim">{missing}</p>
  const [from, to] = covered(range, at, x[0]!, x.at(-1)!)
  return (
    <Chart
      x={x}
      y={y}
      from={from}
      to={to}
      format={format}
      limits={limits}
      note={y.includes(null) && "Garis terputus di waktu yang tidak punya data."}
    />
  )
}

const written = (p: Point) => p.bytes_written

const noon = (day: string) => new Date(`${day}T12:00:00`)
const seconds = (t: string) => Date.parse(t) / 1000

export function WrittenChart({ points, range, at }: Read) {
  const missing = whyMissing(points, written, "Data tertulis")
  const drawn = useMemo(() => (missing ? null : writtenBars(points, range, at)), [missing, points, range, at])
  if (drawn === null) return <p className="dim">{missing}</p>
  const { x, y, bars } = drawn
  if (y.every((v) => v === null)) {
    return <p className="dim">Jumlah per hari belum bisa dihitung. Perlu sedikitnya dua pembacaan yang berhasil, dengan counter yang tidak turun.</p>
  }
  return (
    <Chart
      bars={bars}
      x={x}
      y={y}
      from={x[0]! - 12 * hour}
      to={x.at(-1)! + 12 * hour}
      format={bytes}
      note={
        <>
          Hari pembacaan pertama dan terakhir hanya dihitung sebagian, jadi tidak ikut dalam nilai terendah.
          {bars.some((b) => b.since !== null) && " Tulisan selama PC mati atau service berhenti dihitung pada hari pembacaan berikutnya."}
        </>
      }
    />
  )
}

// writtenBars has a bar for every day of the range, also where nothing was read.
function writtenBars(points: Point[], range: Range, at: Date): { x: number[]; y: (number | null)[]; bars: Bar[] } {
  const [from, to] = covered(range, at, seconds(points[0]!.taken_at), seconds(points.at(-1)!.taken_at))
  const all = days(new Date(from * 1000), new Date(to * 1000))
  const known = new Map(writtenPerDay(points).map((d) => [d.day, d]))
  const read = points.filter((p) => p.status === "ok" && written(p) !== null)
  const ends = [read[0]!, read.at(-1)!].map((p) => dayOf(new Date(p.taken_at)))
  return {
    x: all.map((day) => noon(day).getTime() / 1000),
    y: all.map((day) => known.get(day)?.bytes ?? null),
    bars: all.map((day) => {
      const since = known.get(day)?.sinceDay ?? null
      return { partial: ends.includes(day), since: since && dateText(noon(since)) }
    }),
  }
}

// whyMissing returns null if there is a value to draw.
export function whyMissing(points: Point[], pick: (p: Point) => number | null, name: string): string | null {
  const read = points.filter((p) => p.status === "ok")
  if (points.length === 0) return "Belum ada pembacaan dalam rentang ini."
  if (read.length === 0) return "Tidak ada pembacaan yang berhasil dalam rentang ini."
  return read.some((p) => pick(p) !== null) ? null : `${name} tidak dilaporkan drive ini.`
}
