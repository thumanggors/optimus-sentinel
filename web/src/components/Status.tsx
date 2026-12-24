import { createContext, type ReactNode, useContext } from "react"
import type { Drive, DriveStatus } from "../api"
import { isUsableTime, statusText } from "../format"

// Each status has a shape of its own, so that it can be told without colours.
const shapes: Record<DriveStatus, ReactNode> = {
  no_issues: <circle cx="8" cy="8" r="5.5" />,
  attention: <path d="M8 1.5 14.5 8 8 14.5 1.5 8ZM8 5v3.5M8 10v1.2" />,
  elevated_risk: <path d="M8 2 15 14H1ZM8 6v4M8 11.2v1.3" />,
  critical: (
    <>
      <path className="filled" d="M5.2 1h5.6L15 5.2v5.6L10.8 15H5.2L1 10.8V5.2Z" />
      <path className="cut" d="M8 4v5M8 10.7v1.6" />
    </>
  ),
  unknown: <path d="M3 8h2M7 8h2M11 8h2" />,
}

export function StatusIcon({ status }: { status: DriveStatus }) {
  return (
    <svg className={`icon status-${status}`} viewBox="0 0 16 16" aria-hidden="true">
      {shapes[status]}
    </svg>
  )
}

export function StatusLabel({ status }: { status: DriveStatus }) {
  return (
    <span className="status">
      <StatusIcon status={status} />
      <span>{statusText(status)}</span>
    </span>
  )
}

// Interval is the number of minutes between two readings, or null if it is not known.
export const Interval = createContext<number | null>(null)

// ReadingMarks says what keeps the values of a drive from being its current ones.
export function ReadingMarks({ drive }: { drive: Pick<Drive, "last_status" | "last_read_at" | "stale"> }) {
  const interval = useContext(Interval)
  const now = new Date()
  const at = drive.last_read_at
  // A drive that is unplugged is not read any more, so its last status stays ok.
  const late =
    drive.last_status === "ok" && !drive.stale && at !== null && interval !== null && now.getTime() - Date.parse(at) > 3 * interval * 60_000
  return (
    <>
      {drive.last_status === "failed" && (
        <span className="status">
          <svg className="icon read-failed" viewBox="0 0 16 16" aria-hidden="true">
            <path d="M2 2h12v12H2ZM5 5l6 6M11 5l-6 6" />
          </svg>
          <span>Pembacaan terakhir gagal</span>
        </span>
      )}
      {drive.last_status === "standby" && <span className="tag">Sedang standby</span>}
      {drive.stale && <span className="tag">Data usang</span>}
      {late && <span className="tag">Tidak terbaca lagi</span>}
      {at !== null && !isUsableTime(at, now) && <span className="tag">Waktu tidak diketahui</span>}
    </>
  )
}

// DetailsMark says that the details of a drive could not be read just now.
export function DetailsMark({ detail }: { detail: { data: unknown; failed: boolean } | undefined }) {
  if (!detail?.failed) return null
  return <span className="tag">{detail.data === null ? "Rincian tidak bisa dibaca" : "Rincian tidak bisa diperbarui"}</span>
}
