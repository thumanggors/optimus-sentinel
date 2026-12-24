import { ApiError, request, usualLimit } from "./request"
import { renew, sessionKey } from "./session"

export { ApiError }

// A history has to wait for its turn on the server, which gives up after a minute.
const historyLimit = 60_000

// call sends one request to the API and returns the decoded answer. It throws only
// ApiError. When the session has ended it renews it once and tries again. limit is
// the time in milliseconds for each request.
export async function call<T>(
  method: string,
  path: string,
  body?: unknown,
  limit = /\/history(\?|$)/.test(path) ? historyLimit : usualLimit,
): Promise<T> {
  const key = sessionKey()
  let { status, text } = await request(method, path, key, body, limit)
  if (status === 401 && (await renewedSince(key))) {
    ;({ status, text } = await request(method, path, sessionKey(), body, limit))
  }

  let answer: unknown
  try {
    answer = JSON.parse(text)
  } catch {
    throw new ApiError(status, `Jawaban service tidak bisa dipahami (status ${status}).`)
  }
  if (status < 200 || status > 299) {
    const message = (answer as { error?: unknown } | null)?.error
    throw new ApiError(status, typeof message === "string" ? message : `Service menjawab dengan status ${status}.`)
  }
  return answer as T
}

// renewedSince reports whether there is another session than the one with key,
// and renews it if not. Another call or start may open one at any time.
async function renewedSince(key: string | null): Promise<boolean> {
  if (sessionKey() !== key) return true
  try {
    if (await renew()) return true
  } catch (error) {
    if (sessionKey() === key) throw error
  }
  return sessionKey() !== key
}

// The types below mirror internal/api/dto.go. null means that the value is not
// available. Times are RFC 3339 text.

export type DriveStatus = "no_issues" | "attention" | "elevated_risk" | "critical" | "unknown"
export type Confidence = "high" | "medium" | "low"
export type Kind = "SSD" | "HDD" | "unknown"
export type ReadStatus = "ok" | "standby" | "failed"
export type Severity = "info" | "warning" | "critical"
export type AlertState = "open" | "acknowledged" | "resolved"

// GET /api/drives answers { drives: Drive[] }.
export type Drive = {
  id: string
  model: string | null
  kind: Kind
  status: DriveStatus
  score: number | null
  confidence: Confidence | null
  stale: boolean
  temperature_c: number | null
  last_read_at: string | null // last successful reading
  last_status: ReadStatus | null // of the last attempt
}

// GET /api/drives/{id}
export type DriveDetail = {
  device: Device
  assessment: Assessment | null
  metrics: Metrics | null // of the last successful reading
  last_read_at: string | null
  last_status: ReadStatus | null
  temperature_limits: TemperatureLimits | null // null before the first successful reading
}

// The highest temperatures that scoring accepts. They are defaults when the drive
// reports none, which may be so for only one of them.
export type TemperatureLimits = {
  warn_c: number
  crit_c: number
  default: boolean // about warn_c
  crit_default: boolean
}

export type Device = {
  id: string
  model: string | null
  serial: string | null
  firmware: string | null
  wwn: string | null
  path: string | null
  protocol: string | null // "NVMe", "ATA", or another one that smartctl reports
  kind: Kind
  capacity_bytes: number | null
  rating_tbw_bytes: number | null
  weak_identity: boolean
}

export type Assessment = {
  assessed_at: string
  score: number | null
  status: DriveStatus
  confidence: Confidence
  stale: boolean
  reasons: Reason[]
  wear: Wear
  ruleset_version: string
}

// Reason has either a penalty or a cap.
export type Reason = {
  rule_id: string
  message: string
  penalty: number | null
  cap: number | null
}

export type Wear = {
  available: boolean
  over_five_years: boolean
  min_days: number | null
  max_days: number | null
  method: "percentage_used" | "tbw" | null
  reason: string | null
}

export type ErrorCounters = {
  media_errors: number | null
  error_log_entries: number | null
  reallocated_sectors: number | null
  reported_uncorrect: number | null
  pending_sectors: number | null
  offline_uncorrectable: number | null
  crc_errors: number | null
}

export type Metrics = ErrorCounters & {
  temperature_c: number | null
  temp_warn_c: number | null
  temp_crit_c: number | null
  percentage_used: number | null
  available_spare_pct: number | null
  spare_threshold_pct: number | null
  power_on_hours: number | null
  power_cycles: number | null
  bytes_written: number | null
  bytes_read: number | null
  unsafe_shutdowns: number | null
  critical_warning: number | null
  smart_passed: boolean | null
  prefail_below_threshold: boolean | null
}

// GET /api/drives/{id}/history answers { range, points: Point[] }.
export type Point = ErrorCounters & {
  taken_at: string
  status: ReadStatus
  temperature_c: number | null
  bytes_written: number | null
  percentage_used: number | null
}

// GET /api/alerts answers { alerts: Alert[] }.
export type Alert = {
  id: number
  device_id: string
  rule_id: string
  severity: Severity
  state: AlertState
  message: string
  opened_at: string
  resolved_at: string | null
  last_notified_at: string | null
}

// GET /api/settings
export type Settings = {
  interval_minutes: number
  webhook: { configured: boolean; error: string | null }
}

// GET /api/status
export type Status = { version: string; started_at: string }
