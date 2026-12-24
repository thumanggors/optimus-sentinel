import type { Drive } from "../api"
import { ago, count, kindText, modelText, temperature } from "../format"
import { driveHref } from "../route"
import { StatusLabel } from "./Status"

// limit is the temperature above which the drive itself warns, null if unknown.
export function DriveCard({ drive, limit, now }: { drive: Drive; limit: number | null; now: Date }) {
  return (
    <li className="card">
      <div className="card-head">
        <div className="card-name">
          <h3>
            <a href={driveHref(drive.id)}>{modelText(drive.model)}</a>
          </h3>
          <span className="dim">{kindText(drive.kind)}</span>
        </div>
        <StatusLabel status={drive.status} />
        {drive.stale && <span className="tag">Data usang</span>}
      </div>
      <dl className="card-values">
        <div>
          <dt>Skor</dt>
          <dd className={drive.score === null ? "na" : "score"}>{count(drive.score)}</dd>
        </div>
        <div>
          <dt>Suhu</dt>
          <dd className={drive.temperature_c === null ? "na" : undefined}>
            <Temperature value={drive.temperature_c} limit={limit} />
          </dd>
        </div>
        <div>
          <dt>Terakhir dibaca</dt>
          <dd>{ago(drive.last_read_at, now)}</dd>
        </div>
      </dl>
    </li>
  )
}

export function isHot(value: number | null, limit: number | null): boolean {
  return value !== null && limit !== null && value > limit
}

function Temperature({ value, limit }: { value: number | null; limit: number | null }) {
  if (!isHot(value, limit)) return temperature(value)
  return (
    <>
      <span className="hot">{temperature(value)}</span> <small>di atas ambang</small>
    </>
  )
}
