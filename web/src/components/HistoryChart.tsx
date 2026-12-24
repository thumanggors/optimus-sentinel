import { useMemo } from "react"
import type { Point } from "../api"
import { bytes } from "../format"
import { type Range, toSeries, writtenPerDay } from "../series"
import { Chart, type Limit } from "./Chart"

const hour = 3600 // seconds
const lengths: Record<Range, number> = { "24h": 24 * hour, "7d": 7 * 24 * hour, "30d": 30 * 24 * hour, all: 0 }

export type Read = { points: Point[]; range: Range; at: Date } // at: when the points were received

type Props = Read & {
  name: string // of the metric, to say that it is missing
  pick(p: Point): number | null // must stay the same function
  format(v: number): string
  limits?: Limit[]
}

// HistoryChart shows one metric over the whole range, so that a drive which has not
// been read lately has an empty end instead of a line up to the edge.
export function HistoryChart({ points, range, at, name, pick, format, limits }: Props) {
  const [x, y] = useMemo(() => toSeries(points, pick), [points, pick])
  const missing = whyMissing(points, pick, name)
  if (missing) return <p className="dim">{missing}</p>
  const to = Math.max(at.getTime() / 1000, x.at(-1)!)
  const from = range === "all" ? Math.min(x[0]!, to - hour) : to - lengths[range]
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

export function WrittenChart({ points }: Read) {
  const days = useMemo(() => writtenPerDay(points), [points])
  const [x, y] = useMemo(() => {
    const noons = days.map(({ day }) => new Date(`${day}T12:00:00`).getTime() / 1000)
    return [noons, days.map((d) => d.bytes)] as const
  }, [days])
  const missing = whyMissing(points, written, "Data tertulis")
  if (missing) return <p className="dim">{missing}</p>
  if (y.every((v) => v === null)) {
    return <p className="dim">Jumlah per hari tidak bisa dihitung, karena pembacaan yang berurutan dalam rentang ini terlalu sedikit atau terlalu berjauhan.</p>
  }
  return (
    <Chart
      bars
      x={x}
      y={y as (number | null)[]}
      from={x[0]! - 12 * hour}
      to={x.at(-1)! + 12 * hour}
      format={bytes}
      note="Hari pertama dan hari terakhir hanya dihitung sebagian."
    />
  )
}

// whyMissing returns null if there is a value to draw.
export function whyMissing(points: Point[], pick: (p: Point) => number | null, name: string): string | null {
  const read = points.filter((p) => p.status === "ok")
  if (points.length === 0) return "Belum ada pembacaan dalam rentang ini."
  if (read.length === 0) return "Tidak ada pembacaan yang berhasil dalam rentang ini."
  return read.some((p) => pick(p) !== null) ? null : `${name} tidak dilaporkan drive ini.`
}
