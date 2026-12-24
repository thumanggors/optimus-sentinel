import { useState } from "react"
import type { Drive, Point } from "../api"
import { Heat, limitsOf } from "../components/Limits"
import { HistoryBar, rangeNames } from "../components/HistoryBar"
import { HistoryChart } from "../components/HistoryChart"
import { Section } from "../components/Section"
import { StateView } from "../components/StateView"
import { DetailsMark, ReadingMarks } from "../components/Status"
import { type Detail, useDetails } from "../details"
import { ago, byRisk, modelText, NA, temperature } from "../format"
import { type Histories, useHistories } from "../history"
import type { Poll } from "../poll"
import { driveHref } from "../route"
import type { Range } from "../series"
import { Empty } from "./Overview"

type Props = { drives: Poll<{ drives: Drive[] }>; intervalMinutes: number | null }

export function Temperature({ drives, intervalMinutes }: Props) {
  return (
    <>
      <div className="page-head">
        <h1>Suhu</h1>
      </div>
      <StateView
        poll={drives}
        loading="Memuat data drive."
        empty={(data) => (data.drives.length === 0 ? <Empty intervalMinutes={intervalMinutes} /> : null)}
      >
        {(data) => <Drives drives={byRisk(data.drives)} />}
      </StateView>
    </>
  )
}

function Drives({ drives }: { drives: Drive[] }) {
  const ids = drives.map((d) => d.id)
  const [range, setRange] = useState<Range>("24h")
  const histories = useHistories(ids, range)
  const details = useDetails(ids)
  // The details have an error only when all of them failed.
  const detailOf = (id: string): Detail | undefined => {
    const detail = details.data?.get(id)
    return details.error === null ? detail : { data: detail?.data ?? null, failed: true }
  }
  return (
    <>
      <HistoryBar ids={ids} histories={histories} onRange={setRange} />
      <div className="temperatures">
        {drives.map((d) => (
          <DriveTemperature key={d.id} drive={d} detail={detailOf(d.id)} histories={histories} />
        ))}
      </div>
    </>
  )
}

const degrees = (p: Point) => p.temperature_c

function DriveTemperature({ drive, detail, histories }: { drive: Drive; detail: Detail | undefined; histories: Histories }) {
  const limits = detail?.data?.temperature_limits ?? null
  const history = histories.of(drive.id)
  return (
    <Section className="panel" title={<a href={driveHref(drive.id)}>{modelText(drive.model)}</a>}>
      <p className="now">
        <span className={drive.temperature_c === null ? "na" : "score"}>
          {drive.temperature_c === null ? NA : <Heat value={drive.temperature_c} limits={limits} />}
        </span>
        <small>dibaca {ago(drive.last_read_at, new Date())}</small>
        <ReadingMarks drive={drive} />
        <DetailsMark detail={detail} />
      </p>
      <StateView poll={history} loading={`Memuat riwayat, rentang ${rangeNames[histories.range]}.`}>
        {(points) => (
          <HistoryChart points={points} range={histories.range} at={history.at!} name="Suhu" pick={degrees} format={temperature} limits={limitsOf(limits)} />
        )}
      </StateView>
    </Section>
  )
}
