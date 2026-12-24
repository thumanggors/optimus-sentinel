import { vi } from "vitest"
import type { Alert, Device, Drive, DriveDetail, Metrics, Point, TemperatureLimits } from "./api"

const noMetrics: Metrics = {
  temperature_c: null,
  temp_warn_c: null,
  temp_crit_c: null,
  percentage_used: null,
  available_spare_pct: null,
  spare_threshold_pct: null,
  power_on_hours: null,
  power_cycles: null,
  bytes_written: null,
  bytes_read: null,
  unsafe_shutdowns: null,
  critical_warning: null,
  smart_passed: null,
  prefail_below_threshold: null,
  media_errors: null,
  error_log_entries: null,
  reallocated_sectors: null,
  reported_uncorrect: null,
  pending_sectors: null,
  offline_uncorrectable: null,
  crc_errors: null,
}

export function point(x: Partial<Point> & { taken_at: string }): Point {
  const { temperature_c, bytes_written, percentage_used, ...rest } = noMetrics
  const counters = {
    media_errors: rest.media_errors,
    error_log_entries: rest.error_log_entries,
    reallocated_sectors: rest.reallocated_sectors,
    reported_uncorrect: rest.reported_uncorrect,
    pending_sectors: rest.pending_sectors,
    offline_uncorrectable: rest.offline_uncorrectable,
    crc_errors: rest.crc_errors,
  }
  return { status: "ok", temperature_c, bytes_written, percentage_used, ...counters, ...x }
}

export function drive(x: Partial<Drive> & { id: string }): Drive {
  return {
    model: `Model ${x.id}`,
    kind: "SSD",
    status: "no_issues",
    score: 100,
    confidence: "high",
    stale: false,
    temperature_c: 37,
    last_read_at: new Date().toISOString(),
    last_status: "ok",
    ...x,
  }
}

export function detail(d: Drive, metrics: Partial<Metrics> | null, limits: TemperatureLimits | null = null): DriveDetail {
  return {
    device: {
      id: d.id,
      model: d.model,
      serial: null,
      firmware: null,
      wwn: null,
      path: null,
      protocol: null,
      kind: d.kind,
      capacity_bytes: null,
      rating_tbw_bytes: null,
      weak_identity: false,
    },
    assessment: null,
    metrics: metrics && { ...noMetrics, temperature_c: d.temperature_c, ...metrics },
    last_read_at: d.last_read_at,
    last_status: d.last_status,
    temperature_limits: limits,
  }
}

export const limits = (warn_c: number, isDefault = false): TemperatureLimits => ({
  warn_c,
  crit_c: warn_c + 10,
  default: isDefault,
  crit_default: isDefault,
})

export type Sample = {
  drives: Drive[]
  metrics?: Record<string, Partial<Metrics> | null>
  limits?: Record<string, TemperatureLimits>
  details?: Record<string, Partial<Omit<DriveDetail, "device">> & { device?: Partial<Device> }> // instead of what follows from the rest
  histories?: Record<string, Point[]>
  open?: number
  acknowledged?: number
  interval?: number | null // null = the settings cannot be read
}

// service answers as the real one would with the sample.
export function service(sample: Sample) {
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })
  const alerts = (n = 0) => Array.from({ length: n }, (_, id) => ({ id }) as Alert)
  return async (path: string): Promise<Response> => {
    const url = new URL(path, "http://127.0.0.1")
    const [, id, part] = /^\/api\/drives\/([^/]+)(\/history|\/rating)?$/.exec(url.pathname) ?? []
    if (id !== undefined) {
      const found = sample.drives.find((d) => d.id === decodeURIComponent(id))
      if (!found) return json(404, { error: "drive tidak ditemukan" })
      if (part === "/history") return json(200, { range: url.searchParams.get("range"), points: sample.histories?.[found.id] ?? [] })
      if (part === "/rating") return json(200, {})
      const usual = detail(found, sample.metrics?.[found.id] ?? null, sample.limits?.[found.id])
      const { device, ...rest } = sample.details?.[found.id] ?? {}
      return json(200, { ...usual, ...rest, device: { ...usual.device, ...device } })
    }
    switch (url.pathname) {
      case "/api/drives":
        return json(200, { drives: sample.drives })
      case "/api/alerts": {
        const n = url.searchParams.get("state") === "open" ? sample.open : sample.acknowledged
        return json(200, { alerts: alerts(n).slice(0, Number(url.searchParams.get("limit"))) })
      }
      case "/api/settings":
        return sample.interval === null
          ? json(500, { error: "config rusak" })
          : json(200, { interval_minutes: sample.interval ?? 15, webhook: { configured: false, error: null } })
      case "/api/status":
        return json(200, { version: "1.2.3", started_at: "2026-12-24T00:00:00Z" })
    }
    return json(404, { error: "alamat atau metode tidak dikenal" })
  }
}

// api puts the service in place of fetch.
export function api(sample: Sample) {
  const answer = service(sample)
  const fetch = vi.fn((path: string, _?: RequestInit) => answer(path))
  vi.stubGlobal("fetch", fetch)
  return fetch
}
