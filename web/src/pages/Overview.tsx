import { type ReactNode, useId } from "react"
import { type Alert, type ApiError, call, type Drive, type DriveDetail, type ErrorCounters, type TemperatureLimits } from "../api"
import { DriveCard, isHot, limitName } from "../components/DriveCard"
import { Gauge } from "../components/Gauge"
import { StateView } from "../components/StateView"
import { ReadingMarks, StatusIcon, StatusLabel } from "../components/Status"
import { byRisk, bytes, confidenceText, count, counterLabels, lowest, modelText, NA, temperature } from "../format"
import { type Poll, pollEvery, usePoll, usePolling } from "../poll"
import { driveHref } from "../route"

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

function Empty({ intervalMinutes }: { intervalMinutes: number | null }) {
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
  if (open.data !== null && seen.data !== null) {
    active = open.data.alerts.length + seen.data.alerts.length
    const more = open.data.alerts.length >= alertLimit || seen.data.alerts.length >= alertLimit
    label = active === 0 ? "Tidak ada alert aktif" : `${count(active)}${more ? "+" : ""} alert aktif`
    if (failed) label += ", data lama"
  } else if (failed && (open.data ?? seen.data)?.alerts.length) {
    const known = open.data === null ? seen : open
    active = known.data!.alerts.length
    label = `Sedikitnya ${count(active)} alert aktif${known.error ? ", data lama" : ""}`
  }
  return (
    <a className="pill" href="#/alerts">
      {active > 0 && <StatusIcon status="attention" />}
      <span>{label}</span>
    </a>
  )
}

type Details = Map<string, DriveDetail | null> // null = could not be read

async function readDetails(ids: string[]): Promise<Details> {
  const answers = await Promise.allSettled(ids.map((id) => call<DriveDetail>("GET", `/api/drives/${encodeURIComponent(id)}`)))
  const failures = answers.filter((a) => a.status === "rejected")
  if (failures.length === ids.length) throw failures[0]!.reason as ApiError
  return new Map(answers.map((a, i) => [ids[i]!, a.status === "fulfilled" ? a.value : null]))
}

// noticeOf is the time of the old data that the page has a notice about, if any.
function Drives({ drives, noticeOf }: { drives: Drive[]; noticeOf: Date | null }) {
  // The list has neither temperature limits nor counters.
  const ids = drives.map((d) => d.id).sort()
  const details = usePolling<Details>(ids.join("\n"), () => readDetails(ids), pollEvery)
  const limitsOf = (d: Drive) => details.data?.get(d.id)?.temperature_limits ?? null
  const now = new Date()
  return (
    <>
      <div className="overview-top">
        <Lowest drives={drives} />
        <Section title="Drive" className="drives">
          <ul>
            {drives.map((d) => (
              <DriveCard key={d.id} drive={d} limits={limitsOf(d)} now={now} />
            ))}
          </ul>
        </Section>
      </div>
      <div className="panels">
        <Panel title="Suhu" drives={drives} value={(d) => temperatureOf(d, limitsOf(d))} />
        <StateView
          poll={details}
          loading="Memuat rincian drive."
          notice={noticeOf === null || (details.at !== null && details.at < noticeOf)}
        >
          {(all) => (
            <>
              <Panel title="Data tertulis" drives={drives} value={(d) => ({ text: bytes(all.get(d.id)?.metrics?.bytes_written ?? null) })} />
              <Panel title="Counter error" drives={drives} value={(d) => errorsOf(all.get(d.id)?.metrics ?? null)} />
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

function Section({ title, className, children }: { title: string; className: string; children: ReactNode }) {
  const id = useId()
  return (
    <section className={className} aria-labelledby={id}>
      <h2 id={id}>{title}</h2>
      {children}
    </section>
  )
}

type Value = { text: string; note?: string; hot?: boolean }

function Panel({ title, drives, value }: { title: string; drives: Drive[]; value(d: Drive): Value }) {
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
  const hot = isHot(d.temperature_c, limits)
  return { text, hot, note: `${hot ? "di atas " : ""}${limitName(limits)} ${temperature(limits.warn_c)}` }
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
