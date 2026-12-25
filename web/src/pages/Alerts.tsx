import { type MouseEvent, type ReactNode, useEffect, useRef, useState } from "react"
import { type Alert, type AlertState, type ApiError, call, type Drive, type Severity } from "../api"
import { failureText, StateView } from "../components/StateView"
import { StatusIcon } from "../components/Status"
import { count, dateWithYear, isUsableTime, modelText, NA, timeUnknown } from "../format"
import { type Poll, pollEvery, usePolling } from "../poll"
import { type AlertFilter, alertsHref, alertsQuery, driveHref } from "../route"

const firstPage = 100
const most = 500 // that the API gives

const severities: Record<Severity, { text: string; icon: ReactNode }> = {
  critical: { text: "Kritis", icon: <StatusIcon status="critical" /> },
  warning: { text: "Peringatan", icon: <StatusIcon status="attention" /> },
  info: { text: "Info", icon: <Icon path="M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11ZM8 7v4M8 4.8V6" /> },
}

const states: Record<AlertState, { text: string; icon: ReactNode }> = {
  open: { text: "Terbuka", icon: <Icon path="M3 12h10l-1.5-2V7a3.5 3.5 0 0 0-7 0v3ZM6.5 14h3" /> },
  acknowledged: { text: "Sudah dilihat", icon: <Icon path="M1.5 8C4 3.5 12 3.5 14.5 8 12 12.5 4 12.5 1.5 8ZM8 6.2a1.8 1.8 0 1 0 0 3.6 1.8 1.8 0 0 0 0-3.6Z" /> },
  resolved: { text: "Selesai", icon: <Icon path="M2.5 8.5 6.5 12.5 13.5 4" /> },
}

function Icon({ path }: { path: string }) {
  return (
    <svg className="icon" viewBox="0 0 16 16" aria-hidden="true">
      <path d={path} />
    </svg>
  )
}

// The drives that were missing from the list, and the time of that list. Each is
// looked for once more, as a new drive can have an alert before the list has it.
type Asked = Map<string, Date>

type Props = { filter: AlertFilter; drives: Poll<{ drives: Drive[] }> }

export function Alerts({ filter, drives }: Props) {
  const asked = useRef<Asked>(new Map())
  return (
    <>
      <div className="page-head">
        <h1>Riwayat alert</h1>
      </div>
      <p className="about dim">
        Alert kritis yang terbuka diingatkan lagi setiap 24 jam, sampai ditandai sudah dilihat. Tanda itu tidak menyelesaikan masalahnya: alert selesai
        sendiri setelah tiga pembacaan normal berturut-turut. Alert yang sudah dilihat hanya terbuka lagi bila jumlah kesalahannya naik atau cadangan
        NVMe makin jauh di bawah ambang. Skor yang turun lagi atau suhu yang naik lagi tidak membukanya, tetapi saat baru menjadi kritis muncul alert
        baru.
      </p>
      <div className="filters">
        <Filter
          name="Tingkat"
          options={[[null, "Semua"], ["critical", "Kritis"], ["warning", "Peringatan"], ["info", "Info"]]}
          chosen={filter.severity}
          href={(severity) => alertsHref({ ...filter, severity })}
        />
        <Filter
          name="Status"
          options={[[null, "Semua"], ["open", "Terbuka"], ["acknowledged", "Sudah dilihat"], ["resolved", "Selesai"]]}
          chosen={filter.state}
          href={(state) => alertsHref({ ...filter, state })}
        />
      </div>
      <List key={alertsHref(filter)} filter={filter} drives={drives} asked={asked.current} />
    </>
  )
}

type FilterProps<T> = { name: string; options: [T | null, string][]; chosen: T | null; href(value: T | null): string }

// Links, so that the filter is in the address, and back and reload keep it.
function Filter<T extends string>({ name, options, chosen, href }: FilterProps<T>) {
  return (
    <div className="filter">
      <span aria-hidden="true">{name}</span>
      <div className="ranges" role="group" aria-label={name}>
        {options.map(([value, text]) => (
          <a key={text} href={href(value)} aria-current={value === chosen ? "true" : undefined}>
            {text}
          </a>
        ))}
      </div>
    </div>
  )
}

type Answer = { alerts: Alert[]; older: "none" | "some" | "unknown" }

function List({ filter, drives, asked }: Props & { asked: Asked }) {
  const [all, setAll] = useState(false)
  const alerts = usePolling<Answer>(
    "alerts",
    async () => {
      const limit = all ? most : firstPage + 1 // one more than is shown, to know whether there are older ones
      const { alerts } = await call<{ alerts: Alert[] }>("GET", `/api/alerts${alertsQuery({ ...filter, limit })}`)
      if (all) return { alerts, older: alerts.length < most ? "none" : "unknown" }
      return { alerts: alerts.slice(0, firstPage), older: alerts.length > firstPage ? "some" : "none" }
    },
    pollEvery,
  )
  const { data, error, at } = alerts

  const list = useRef<HTMLUListElement>(null)
  const [loadingAll, setLoadingAll] = useState(false)
  useEffect(() => {
    if (all) alerts.reload()
  }, [all])
  useEffect(() => {
    if (!loadingAll) return
    setLoadingAll(false)
    // The button is gone, so the focus goes on where the new alerts begin.
    if (data?.older !== "some") (list.current?.children[firstPage] as HTMLElement | undefined)?.focus()
  }, [at, error])
  const loadAll = () => {
    if (loadingAll) return
    setLoadingAll(true)
    if (all) alerts.reload() // the last time failed
    else setAll(true)
  }

  const said = useRef<HTMLParagraphElement>(null)
  const [saying, setSaying] = useState<string | null>(null)
  const settled = (row: HTMLElement, text: string) => {
    setSaying(text)
    alerts.reload()
    if (!row.contains(document.activeElement)) return
    // The button goes away, and with this filter the whole row.
    const next = filter.state === "open" ? (row.nextElementSibling ?? row.previousElementSibling ?? said.current) : row
    ;(next as HTMLElement).focus({ preventScroll: next === said.current })
  }

  const reload = () => [drives, alerts].forEach((poll) => poll.reload())
  const filtered = filter.severity !== null || filter.state !== null
  return (
    <>
      <p ref={said} className="said" role="status" tabIndex={-1}>
        {saying}
      </p>
      <StateView
        poll={{ ...alerts, reload }}
        loading="Memuat alert."
        empty={({ alerts }) =>
          alerts.length === 0 ? (
            <div className="state">
              <p>{filtered ? "Tidak ada alert yang cocok dengan filter." : "Belum ada alert."}</p>
            </div>
          ) : null
        }
      >
        {({ alerts, older }) => (
          <>
            <p className="dim">
              {count(alerts.length)} alert{older !== "none" && " terbaru"}, dari yang paling baru
            </p>
            <ul ref={list} className="alerts">
              {alerts.map((a) => (
                <Row key={a.id} alert={a} at={at!} drives={drives} asked={asked} onSettled={settled} />
              ))}
            </ul>
            {older === "some" && (
              <div className="older">
                <p>Masih ada alert yang lebih lama.</p>
                <button type="button" aria-disabled={loadingAll} onClick={loadAll}>
                  Muat sampai {most} alert
                </button>
                <p role="status">{loadingAll && "Memuat alert yang lebih lama."}</p>
              </div>
            )}
            {older === "unknown" && (
              <p className="older">Halaman ini menampilkan paling banyak {most} alert. Yang lebih lama tidak dimuat, bila ada. Pakai filter untuk mempersempit.</p>
            )}
          </>
        )}
      </StateView>
    </>
  )
}

type RowProps = {
  alert: Alert
  at: Date // of the list
  drives: Props["drives"]
  asked: Asked
  onSettled(row: HTMLElement, text: string): void
}

function Row({ alert, at, drives, asked, onSettled }: RowProps) {
  const [sending, setSending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // The list in which this alert was marked. A later one knows better: the alert may
  // have been opened again.
  const [markedIn, setMarkedIn] = useState<Date | null>(null)
  const newest = useRef(at)
  useEffect(() => {
    newest.current = at
  })
  const row = useRef<HTMLLIElement>(null)
  const message = `alert-${alert.id}`

  const mark = async (event: MouseEvent) => {
    event.preventDefault()
    if (sending) return
    setSending(true)
    setError(null)
    try {
      await call("POST", `/api/alerts/${alert.id}/ack`)
      setMarkedIn(newest.current)
      if (row.current) onSettled(row.current, `Ditandai sudah dilihat: ${alert.message}`)
    } catch (e) {
      const { status } = e as ApiError
      if (status !== 404 && status !== 409) setError(failureText(e as ApiError))
      else if (row.current) onSettled(row.current, "Alert itu tidak terbuka lagi. Daftar sudah diminta ulang.")
    }
    setSending(false)
  }

  const state = markedIn === at ? "acknowledged" : alert.state
  return (
    <li ref={row} className="alert" tabIndex={-1}>
      <div className="alert-what">
        <p className="alert-marks">
          <span className="status">
            {severities[alert.severity].icon}
            <span>{severities[alert.severity].text}</span>
          </span>
          <span className={state === "open" ? "status" : "status dim"}>
            {states[state].icon}
            <span>{states[state].text}</span>
          </span>
        </p>
        <p id={message} className="alert-message">
          {alert.message}
        </p>
        <p>
          <DriveName id={alert.device_id} drives={drives} asked={asked} />
        </p>
      </div>
      <dl>
        <Time name="Dibuka" iso={alert.opened_at} />
        <Time name="Selesai" iso={alert.resolved_at} missing="belum" />
        <Time name="Terakhir masuk antrean notifikasi" iso={alert.last_notified_at} missing="belum pernah" />
      </dl>
      {state === "open" && (
        <div className="alert-action">
          <button type="button" aria-disabled={sending} aria-describedby={message} onClick={mark}>
            Tandai sudah dilihat
          </button>
          <p className="field-error" role="alert">
            {error}
          </p>
        </div>
      )}
    </li>
  )
}

function DriveName({ id, drives, asked }: { id: string; drives: Props["drives"]; asked: Asked }) {
  const { data, error, at, reload } = drives
  const drive = data?.drives.find((d) => d.id === id)
  const missing = data !== null && error === null && !drive
  useEffect(() => {
    if (!missing || asked.has(id)) return
    const running = [...asked.values()].includes(at!)
    asked.set(id, at!)
    if (!running) reload()
  }, [missing, id])
  if (!drive) {
    const searching = data === null || !asked.has(id) || asked.get(id) === at
    return <span className="dim">{error ? `Nama drive ${NA}` : searching ? "Memuat nama drive" : "Drive tidak dikenal"}</span>
  }
  return <a href={driveHref(id)}>{modelText(drive.model)}</a>
}

function Time({ name, iso, missing }: { name: string; iso: string | null; missing?: string }) {
  return (
    <div>
      <dt>{name}</dt>
      <dd>{iso === null ? missing : isUsableTime(iso, new Date()) ? <time dateTime={iso}>{dateWithYear(new Date(iso))}</time> : timeUnknown}</dd>
    </div>
  )
}
