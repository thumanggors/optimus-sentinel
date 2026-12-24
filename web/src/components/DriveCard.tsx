import type { ReactNode } from "react"
import type { Drive, TemperatureLimits } from "../api"
import { ago, count, kindText, modelText, temperature } from "../format"
import { driveHref } from "../route"
import { ReadingMarks, StatusLabel } from "./Status"

type Props = {
  drive: Drive
  limits: TemperatureLimits | null // null as long as they are not known
  now: Date
  mark: ReactNode // about the limits
}

export function DriveCard({ drive, limits, now, mark }: Props) {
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
        <ReadingMarks drive={drive} />
        {mark}
      </div>
      <dl className="card-values">
        <div>
          <dt>Skor</dt>
          <dd className={drive.score === null ? "na" : "score"}>{count(drive.score)}</dd>
        </div>
        <div>
          <dt>Suhu</dt>
          <dd className={drive.temperature_c === null ? "na" : undefined}>
            <Temperature value={drive.temperature_c} limits={limits} />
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

export function isHot(value: number | null, limits: TemperatureLimits | null): boolean {
  return value !== null && limits !== null && value > limits.warn_c
}

export function limitName(limits: TemperatureLimits): string {
  return limits.default ? "ambang bawaan" : "ambang"
}

function Temperature({ value, limits }: { value: number | null; limits: TemperatureLimits | null }) {
  if (limits === null || !isHot(value, limits)) return temperature(value)
  return (
    <>
      <span className="hot">{temperature(value)}</span> <small>di atas {limitName(limits)}</small>
    </>
  )
}
