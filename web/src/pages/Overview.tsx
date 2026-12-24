import type { ReactNode } from "react"
import type { Alert, Drive, ErrorCounters, TemperatureLimits } from "../api"
import { DriveCard } from "../components/DriveCard"
import { Gauge } from "../components/Gauge"
import { aboveText, exceeded, limitsOf, limitText } from "../components/Limits"
import { Section } from "../components/Section"
import { StateView } from "../components/StateView"
import { DetailsMark, ReadingMarks, StatusIcon, StatusLabel } from "../components/Status"
import { useDetails } from "../details"
import { byRisk, bytes, confidenceText, count, counterLabels, lowest, modelText, NA, temperature } from "../format"
import { type Poll, pollEvery, usePoll } from "../poll"
import { type AlertFilter, alertsHref, driveHref } from "../route"

const alertLimit = 500 // the most that the API gives

type AlertList = { alerts: Alert[] }

type Props = { drives: Poll<{ drives: Drive[] }>; intervalMinutes: number | null }

export function Overview({ drives, intervalMinutes }: Props) {
  const open = usePoll<AlertList>(`/api/alerts?state=open&limit=${alertLimit}`, pollEvery)
  const seen = usePoll<AlertList>(`/api/alerts?state=acknowledged&limit=${alertLimit}`, pollEvery)
  const reload = () => [drives, open, seen].forEach((poll) => poll.reload())
  return (
    <>
      <div className="page-head">
        <h1>Ringkasan</h1>
        <AlertPill open={open} seen={seen} />
      </div>
      <StateView
        poll={{ ...drives, reload }}
        loading="Memuat data drive."
        empty={(data) => (data.drives.length === 0 ? <Empty intervalMinutes={intervalMinutes} /> : null)}
      >
        {(data) => <Drives drives={byRisk(data.drives)} noticeOf={drives.error && drives.at} />}
      </StateView>
    </>
  )
}

export function Empty({ intervalMinutes }: { intervalMinutes: number | null }) {
  return (
    <div className="state">
      <p>Belum ada drive yang terbaca.</p>
      <p className="dim">
        {intervalMinutes === null ? "Service membaca drive secara berkala." : `Service membaca drive setiap ${count(intervalMinutes)} menit.`}{" "}
        Drive muncul di sini setelah pembacaan pertama.
      </p>
    </div>
  )
}

function AlertPill({ open, seen }: { open: Poll<AlertList>; seen: Poll<AlertList> }) {
  const failed = open.error !== null || seen.error !== null

  let label = failed ? `Jumlah alert ${NA}` : "Memuat alert"
  let active = 0
  let state: AlertFilter["state"] = null // the API takes one, so none for a mix
  if (open.data !== null && seen.data !== null) {
    active = open.data.alerts.length + seen.data.alerts.length
    const more = open.data.alerts.length >= alertLimit || seen.data.alerts.length >= alertLimit
    label = active === 0 ? "Tidak ada alert aktif" : `${count(active)}${more ? "+" : ""} alert aktif`
    if (failed) label += ", data lama"
    if (active > 0 && !failed) {
      if (seen.data.alerts.length === 0) state = "open"
      if (open.data.alerts.length === 0) state = "acknowledged"
    }
  } else if (failed && (open.data ?? seen.data)?.alerts.length) {
    const known = open.data === null ? seen : open
    active = known.data!.alerts.length
    label = `Sedikitnya ${count(active)} alert aktif${known.error ? ", data lama" : ""}`
  }
  return (
    <a className="pill" href={alertsHref({ severity: null, state })}>
      {active > 0 && <StatusIcon status="attention" />}
      <span>{label}</span>
    </a>
  )
}

// noticeOf is the time of the old data that the page has a notice about, if any.
function Drives({ drives, noticeOf }: { drives: Drive[]; noticeOf: Date | null }) {
  // The list has neither temperature limits nor counters.
  const details = useDetails(drives.map((d) => d.id))
  const limits = (d: Drive) => details.of(d.id)?.data?.temperature_limits ?? null
  const metricsOf = (d: Drive) => details.of(d.id)?.data?.metrics ?? null
  const mark = (d: Drive) => <DetailsMark detail={details.of(d.id)} />
  const now = new Date()
  return (
    <>
      <div className="overview-top">
        <Lowest drives={drives} />
        <Section title="Drive" className="drives">
          <ul>
            {drives.map((d) => (
              <DriveCard key={d.id} drive={d} limits={limits(d)} now={now} mark={mark(d)} />
            ))}
          </ul>
        </Section>
      </div>
      <div className="panels">
        <Panel title="Suhu" drives={drives} mark={mark} value={(d) => temperatureOf(d, limits(d))} />
        <StateView
          poll={details}
          loading="Memuat rincian drive."
          notice={noticeOf === null || (details.at !== null && details.at < noticeOf)}
        >
          {() => (
            <>
              <Panel title="Data tertulis" drives={drives} mark={mark} value={(d) => ({ text: bytes(metricsOf(d)?.bytes_written ?? null) })} />
              <Panel title="Counter error" drives={drives} mark={mark} value={(d) => errorsOf(metricsOf(d))} />
            </>
          )}
        </StateView>
      </div>
    </>
  )
}

function Lowest({ drives }: { drives: Drive[] }) {
  const worst = lowest(drives)
  const unscored = drives.filter((d) => d.score === null).length
  return (
    <Section title="Skor drive terendah" className="lowest">
      <Gauge score={worst?.score ?? null} status={worst?.status ?? "unknown"} />
      {worst !== null && (
        <>
          <p className="lowest-name">
            <a href={driveHref(worst.id)}>{modelText(worst.model)}</a>
          </p>
          <StatusLabel status={worst.status} />
          <p className="dim">Keyakinan {confidenceText(worst.confidence)}</p>
          <ReadingMarks drive={worst} />
          {unscored > 0 && <p className="unscored">{count(unscored)} drive tidak bisa dinilai</p>}
        </>
      )}
    </Section>
  )
}

type Value = { text: string; note?: string; hot?: boolean }

type PanelProps = { title: string; drives: Drive[]; mark(d: Drive): ReactNode; value(d: Drive): Value }

function Panel({ title, drives, mark, value }: PanelProps) {
  return (
    <Section title={title} className="panel">
      <dl>
        {drives.map((d) => {
          const { text, note, hot } = value(d)
          return (
            <div key={d.id}>
              <dt>
                {modelText(d.model)}
                <ReadingMarks drive={d} />
                {mark(d)}
              </dt>
              <dd>
                <span className={hot ? "hot" : text === NA ? "na" : undefined}>{text}</span>
                {note && <small>{note}</small>}
              </dd>
            </div>
          )
        })}
      </dl>
    </Section>
  )
}

function temperatureOf(d: Drive, limits: TemperatureLimits | null): Value {
  const text = temperature(d.temperature_c)
  if (d.temperature_c === null || limits === null) return { text }
  const known = limitsOf(limits)
  const above = exceeded(d.temperature_c, known)
  return { text, hot: above !== undefined, note: above ? aboveText(above) : limitText(known[0]!) }
}

// errorsOf shows the most telling counter that is not 0. The counters mean different
// things, so a sum of them would mean nothing.
function errorsOf(metrics: ErrorCounters | null): Value {
  const reported = counterLabels.filter(([key]) => (metrics?.[key] ?? null) !== null)
  if (reported.length === 0) return { text: NA }
  const [first, ...others] = reported.filter(([key]) => metrics![key] !== 0)
  if (!first) return { text: "0", note: "di semua counter yang dilaporkan" }
  const [key, label] = first
  return { text: count(metrics![key]), note: others.length ? `${label}, dan ${others.length} counter lain` : label }
}
