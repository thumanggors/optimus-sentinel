import { type ReactNode, useState } from "react"
import type { Assessment, Device, DriveDetail, Kind, Metrics, Point, Reason, Wear } from "../api"
import { Gauge } from "../components/Gauge"
import { HistoryBar, rangeNames } from "../components/HistoryBar"
import { HistoryChart, type Read, whyMissing, WrittenChart } from "../components/HistoryChart"
import { Heat, limitsOf } from "../components/Limits"
import { RatingForm } from "../components/RatingForm"
import { Section } from "../components/Section"
import { StateView } from "../components/StateView"
import { ReadingMarks, StatusLabel } from "../components/Status"
import { ago, bytes, confidenceText, count, counterLabels, dateAndTime, kindText, modelText, NA, percent, temperature } from "../format"
import { useHistories } from "../history"
import { pollEvery, usePoll } from "../poll"
import { drivePath } from "../route"
import { type Range, summary, toSeries } from "../series"

export function DrivePage({ id }: { id: string }) {
  const poll = usePoll<DriveDetail>(drivePath(id), pollEvery)
  if (poll.error?.status === 404) {
    return (
      <>
        <h1>Drive tidak ditemukan</h1>
        <div className="state">
          <p>Tidak ada drive dengan alamat ini di data Optimus Sentinel.</p>
          <p>
            <a href="#/">Buka Ringkasan</a>
          </p>
        </div>
      </>
    )
  }
  return (
    <>
      <div className="page-head">
        <h1>{poll.data === null ? "Detail drive" : modelText(poll.data.device.model)}</h1>
        {poll.data !== null && <LastRead detail={poll.data} />}
      </div>
      <StateView poll={poll} loading="Memuat data drive.">
        {(detail) => <Details id={id} detail={detail} reload={poll.reload} />}
      </StateView>
    </>
  )
}

// LastRead tells how current all values of the page are.
function LastRead({ detail }: { detail: DriveDetail }) {
  return (
    <p className="read-state">
      <span className="dim">
        {detail.last_read_at === null ? "Belum pernah berhasil dibaca" : `Dibaca ${ago(detail.last_read_at, new Date())}`}
      </span>
      <ReadingMarks drive={{ last_status: detail.last_status, last_read_at: detail.last_read_at, stale: detail.assessment?.stale ?? true }} />
    </p>
  )
}

function Details({ id, detail, reload }: { id: string; detail: DriveDetail; reload(): void }) {
  const { device, assessment, metrics } = detail
  return (
    <>
      <div className="overview-top">
        <Section title="Skor" className="lowest">
          <Gauge score={assessment?.score ?? null} status={assessment?.status ?? "unknown"} />
          {assessment === null ? (
            <p className="dim">Belum ada penilaian</p>
          ) : (
            <>
              {assessment.score !== null && <StatusLabel status={assessment.status} />}
              <p className="dim">
                Keyakinan {confidenceText(assessment.confidence)}, dinilai {ago(assessment.assessed_at, new Date())}
              </p>
            </>
          )}
        </Section>
        <div className="verdict">
          <Section title="Alasan skor" className="panel">
            <Reasons assessment={assessment} metrics={metrics} />
          </Section>
          <Section title="Perkiraan keausan" className="panel wear">
            <WearText kind={device.kind} wear={assessment?.wear ?? null} />
            {device.kind !== "HDD" && <RatingForm id={id} rating={device.rating_tbw_bytes} onSaved={reload} />}
          </Section>
        </div>
      </div>
      <History id={id} detail={detail} />
      <div className="charts">
        <AllMetrics detail={detail} />
        <Identity device={device} />
      </div>
    </>
  )
}

function Reasons({ assessment, metrics }: { assessment: Assessment | null; metrics: Metrics | null }) {
  if (assessment === null || metrics === null) return <p className="dim">Belum ada pembacaan yang berhasil untuk dinilai.</p>
  return (
    <>
      {assessment.score === null && <p>Drive ini tidak melaporkan metrik yang dibutuhkan untuk menghitung skor.</p>}
      {assessment.reasons.length > 0 ? (
        <ul className="reasons">
          {assessment.reasons.map((r) => (
            <li key={r.rule_id}>
              <span>{messageOf(r)}</span>
              <strong>{effectOf(r)}</strong>
            </li>
          ))}
        </ul>
      ) : (
        assessment.score !== null && <p>Tidak ada aturan yang mengurangi skor drive ini.</p>
      )}
    </>
  )
}

const effectOf = ({ penalty, cap }: Reason) => (cap !== null ? `skor maksimum ${cap}` : penalty !== null ? `penalti ${penalty}` : "")

// The message repeats the effect in brackets, which has a place of its own here.
const messageOf = (r: Reason) => r.message.replace(` (${effectOf(r)})`, "")

function WearText({ kind, wear }: { kind: Kind; wear: Wear | null }) {
  if (kind === "HDD") return <p>Tidak ada perkiraan untuk HDD.</p>
  if (!wear?.available || wear.min_days === null || wear.max_days === null) {
    return (
      <div>
        <p className="wear-range">Belum bisa diperkirakan</p>
        <p className="dim">{wear?.reason ?? "Belum ada penilaian"}.</p>
      </div>
    )
  }
  const { min_days: min, max_days: max } = wear
  const days = min === max ? count(min) : `${count(min)} sampai ${count(max)}`
  return (
    <div>
      <p className="wear-range">{wear.over_five_years ? "Lebih dari 5 tahun" : `${days} hari`}</p>
      <p className="dim">
        Sampai batas keausan tercapai, dihitung dari {wear.method === "tbw" ? "data tertulis dan rating TBW" : "nilai keausan yang dilaporkan drive"}. Drive
        bisa rusak lebih awal karena sebab lain.
      </p>
    </div>
  )
}

const degrees = (p: Point) => p.temperature_c
const used = (p: Point) => p.percentage_used

function History({ id, detail }: { id: string; detail: DriveDetail }) {
  const [range, setRange] = useState<Range>("7d")
  const histories = useHistories([id], range)
  const history = histories.of(id)
  return (
    <Section title="Riwayat" className="history">
      <HistoryBar ids={[id]} histories={histories} onRange={setRange} />
      <StateView poll={history} loading={`Memuat riwayat, rentang ${rangeNames[range]}.`}>
        {(points) => {
          const read: Read = { points, range, at: history.at! }
          return (
            <div className="charts">
              <Figure title="Suhu" wide>
                <HistoryChart {...read} name="Suhu" pick={degrees} format={temperature} limits={limitsOf(detail.temperature_limits)} />
              </Figure>
              <Figure title="Data tertulis per hari">
                <WrittenChart {...read} />
              </Figure>
              <Figure title="Keausan terpakai">
                <HistoryChart {...read} name="Keausan terpakai" pick={used} format={percent} />
              </Figure>
              <Counters {...read} />
            </div>
          )
        }}
      </StateView>
    </Section>
  )
}

function Figure({ title, wide = false, children }: { title: string; wide?: boolean; children: ReactNode }) {
  return (
    <div className={wide ? "panel wide" : "panel"}>
      <h3>{title}</h3>
      {children}
    </div>
  )
}

const counters = counterLabels.map(([key, label]) => ({ key, label, pick: (p: Point) => p[key] }))

// Counters have a chart each, as they mean different things and have different
// sizes. One that did not change has nothing to draw and is told in a line.
function Counters(read: Read) {
  const found = counters.map((c) => {
    const [x, y] = toSeries(read.points, c.pick)
    const at = summary(y)
    return { ...c, x, y, at, changed: at !== null && y[at.lowest!] !== y[at.highest] }
  })
  const reported = found.filter((c) => c.at !== null)
  const changing = reported.filter((c) => c.changed)
  const steady = reported.filter((c) => !c.changed)
  const missing = found.filter((c) => c.at === null)
  return (
    <>
      {changing.map((c) => (
        <Figure key={c.key} title={c.label}>
          <HistoryChart {...read} name={c.label} pick={c.pick} format={count} />
        </Figure>
      ))}
      <Figure title={changing.length > 0 ? "Counter error lain" : "Counter error"} wide>
        {reported.length === 0 ? (
          <p className="dim">{whyMissing(read.points, () => null, "Counter error")}</p>
        ) : (
          <>
            <dl hidden={steady.length === 0}>
              {steady.map((c) => (
                <Row key={c.key} label={c.label}>
                  {count(c.y[c.at!.latest]!)}{" "}
                  <small>
                    {c.at!.count === 1 ? "satu pembacaan," : "tidak berubah sampai"} {dateAndTime(new Date(c.x[c.at!.latest]! * 1000))}
                  </small>
                </Row>
              ))}
            </dl>
            {missing.length > 0 && <p className="dim">Yang tidak dilaporkan drive ini: {missing.map((c) => c.label).join(", ")}.</p>}
          </>
        )}
      </Figure>
    </>
  )
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  )
}

type Fact = [label: string, value: ReactNode]

function Facts({ title, facts, children }: { title: string; facts: Fact[]; children?: ReactNode }) {
  return (
    <Section title={title} className="panel">
      <dl>
        {facts.map(([label, value]) => (
          <Row key={label} label={label}>
            {value === NA ? <span className="na">{NA}</span> : value}
          </Row>
        ))}
      </dl>
      {children}
    </Section>
  )
}

const hours = (v: number | null) => (v === null ? NA : `${count(v)} jam`)
const yesNo = (v: boolean | null, yes: string, no: string) => (v === null ? NA : v ? yes : no)
const warningBits = (v: number | null) => (v === null ? NA : v === 0 ? "tidak ada" : `0x${v.toString(16).toUpperCase().padStart(2, "0")}`)

function AllMetrics({ detail: { metrics, temperature_limits } }: { detail: DriveDetail }) {
  const get = <K extends keyof Metrics>(key: K) => (metrics?.[key] ?? null) as Metrics[K]
  return (
    <>
      <Facts
        title="Suhu dan keausan"
        facts={[
          ["Suhu", get("temperature_c") === null ? NA : <Heat value={get("temperature_c")} limits={temperature_limits} />],
          ["Ambang peringatan suhu dari drive", temperature(get("temp_warn_c"))],
          ["Ambang kritis suhu dari drive", temperature(get("temp_crit_c"))],
          ["Keausan terpakai", percent(get("percentage_used"))],
          ["Cadangan tersisa", percent(get("available_spare_pct"))],
          ["Ambang cadangan", percent(get("spare_threshold_pct"))],
        ]}
      />
      <Facts
        title="Pemakaian"
        facts={[
          ["Data tertulis", bytes(get("bytes_written"))],
          ["Data dibaca", bytes(get("bytes_read"))],
          ["Waktu menyala", hours(get("power_on_hours"))],
          ["Jumlah dinyalakan", count(get("power_cycles"))],
          ["Mati mendadak", count(get("unsafe_shutdowns"))],
        ]}
      />
      <Facts
        title="SMART dan counter error"
        facts={[
          ["Hasil SMART dari drive", yesNo(get("smart_passed"), "lolos", "gagal")],
          ["Atribut prefail di bawah ambang", yesNo(get("prefail_below_threshold"), "ada", "tidak ada")],
          ["Peringatan kritis NVMe", warningBits(get("critical_warning"))],
          ...counterLabels.map(([key, label]): Fact => [label, count(get(key))]),
        ]}
      />
    </>
  )
}

function Identity({ device: d }: { device: Device }) {
  return (
    <Facts
      title="Identitas"
      facts={[
        ["Model", d.model ?? NA],
        ["Nomor seri", d.serial ?? NA],
        ["Firmware", d.firmware ?? NA],
        ["WWN", d.wwn ?? NA],
        ["Jenis", d.kind === "unknown" ? NA : kindText(d.kind)],
        ["Protokol", d.protocol ?? NA],
        ["Kapasitas", bytes(d.capacity_bytes)],
        ["Alamat di sistem", d.path ?? NA],
      ]}
    >
      {d.weak_identity && (
        <p className="dim">Drive ini tidak punya identitas yang pasti unik, jadi riwayatnya bisa tercampur dengan drive lain.</p>
      )}
    </Facts>
  )
}
