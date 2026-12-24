import type { Confidence, Drive, ErrorCounters, Kind } from "./api"

export const NA = "tidak tersedia"

const locale = "id-ID"
const whole = new Intl.NumberFormat(locale, { maximumFractionDigits: 0 })
const oneDecimal = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 })
const timeOfDay = new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit" })
const exactTime = new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", second: "2-digit" })
const day = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short" })
const month = new Intl.DateTimeFormat(locale, { month: "short", year: "numeric" })
const withYear = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" })
const dayAndTime = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" })

export function count(v: number | null): string {
  return v === null ? NA : whole.format(v)
}

export function temperature(v: number | null): string {
  return v === null ? NA : `${count(v)} °C`
}

export function percent(v: number | null): string {
  return v === null ? NA : `${count(v)}%`
}

// TB is the largest unit: that is how drives are rated for written data.
const units = ["B", "kB", "MB", "GB", "TB"]

export function bytes(v: number | null): string {
  if (v === null) return NA
  let unit = 0
  while (unit < units.length - 1 && Math.round(v * 10) / 10 >= 1000) {
    v /= 1000
    unit++
  }
  return `${oneDecimal.format(v)} ${units[unit]}`
}

const minute = 60_000
export const timeUnknown = "waktu tidak diketahui"

// isUsableTime is false for a time too far in the future, which a wrong clock gave.
export function isUsableTime(iso: string, now: Date): boolean {
  return Date.parse(iso) <= now.getTime() + 5 * minute
}

export function ago(iso: string | null, now: Date): string {
  if (iso === null) return "belum pernah"
  if (!isUsableTime(iso, now)) return timeUnknown
  const minutes = Math.floor((now.getTime() - Date.parse(iso)) / minute)
  if (minutes < 1) return "baru saja" // or a clock that is slightly behind
  if (minutes < 60) return `${minutes} menit lalu`
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)} jam lalu`
  return `${count(Math.floor(minutes / (24 * 60)))} hari lalu`
}

// clock is the time of at, with its day if that is not today.
export function clock(at: Date, now: Date): string {
  return (at.toDateString() === now.toDateString() ? timeOfDay : dayAndTime).format(at)
}

export function dateText(at: Date): string {
  return day.format(at)
}

export function dateAndTime(at: Date): string {
  return dayAndTime.format(at)
}

export function dateWithYear(at: Date): string {
  return withYear.format(at)
}

export function timeText(at: Date): string {
  return timeOfDay.format(at)
}

export function monthText(at: Date): string {
  return month.format(at)
}

export function clockWithSeconds(at: Date): string {
  return exactTime.format(at)
}

const statusTexts: Record<Drive["status"], string> = {
  no_issues: "Tidak ada tanda masalah",
  attention: "Perlu diperhatikan",
  elevated_risk: "Risiko meningkat, pastikan backup",
  critical: "Kritis, backup sekarang",
  unknown: "Tidak bisa dinilai",
}

export function statusText(s: Drive["status"]): string {
  return statusTexts[s]
}

export function confidenceText(c: Confidence | null): string {
  return c === null ? NA : { high: "tinggi", medium: "sedang", low: "rendah" }[c]
}

export function kindText(kind: Kind): string {
  return kind === "unknown" ? `Jenis ${NA}` : kind
}

export function modelText(model: string | null): string {
  return model ?? `Model ${NA}`
}

// The most telling counter first.
export const counterLabels: [keyof ErrorCounters, string][] = [
  ["media_errors", "Kesalahan media"],
  ["offline_uncorrectable", "Sektor tak terkoreksi saat pemindaian offline"],
  ["pending_sectors", "Sektor pending"],
  ["reported_uncorrect", "Kesalahan tak terkoreksi yang dilaporkan"],
  ["reallocated_sectors", "Sektor yang direalokasi"],
  ["crc_errors", "Kesalahan CRC"],
  ["error_log_entries", "Entri log kesalahan"],
]

// The scores at which the status changes, see statusFor in internal/scoring.
export const scoreLimits = { critical: 40, elevatedRisk: 65, attention: 85 }

// byRisk orders drives by score. Those that cannot be assessed come after the
// critical ones.
export function byRisk(drives: Drive[]): Drive[] {
  const rank = ({ score }: Drive) => (score === null ? scoreLimits.critical - 0.5 : score)
  return drives.toSorted(
    (a, b) =>
      rank(a) - rank(b) || modelText(a.model).localeCompare(modelText(b.model), locale) || (a.id < b.id ? -1 : 1),
  )
}

// lowest returns the drive with the lowest score, or null if none has one.
export function lowest(drives: Drive[]): Drive | null {
  let found: Drive | null = null
  for (const d of drives) {
    if (d.score !== null && (found === null || d.score < found.score!)) found = d
  }
  return found
}
