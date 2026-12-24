import type { ReactNode } from "react"
import type { Drive } from "../api"
import { ago, count, isUsableTime, NA, timeUnknown } from "../format"
import type { Route } from "../route"
import { StatusIcon } from "./Status"

const links: { page: Route["page"]; href: string; label: string; icon: ReactNode }[] = [
  { page: "overview", href: "#/", label: "Ringkasan", icon: <path d="M3 15A8 8 0 1 1 17 15M10 11l4-5" /> },
  {
    page: "temperature",
    href: "#/temperature",
    label: "Suhu",
    icon: <path d="M7 11V3h4v8a4 4 0 1 1-4 0ZM14 4h4M14 8h3" />,
  },
  {
    page: "alerts",
    href: "#/alerts",
    label: "Riwayat alert",
    icon: <path d="M3 15h14l-2-3V8A5 5 0 0 0 5 8v4ZM8 18h4" />,
  },
  {
    page: "settings",
    href: "#/settings",
    label: "Pengaturan",
    icon: <path d="M2 6h8M14 6h4M10 4h4v4h-4ZM2 14h3M9 14h9M5 12h4v4H5Z" />,
  },
]

type Props = {
  page: Route["page"]
  version: string | null
  drives: Drive[] | null // null = not known
  intervalMinutes: number | null
}

export function Sidebar({ page, version, drives, intervalMinutes }: Props) {
  return (
    <header className="sidebar">
      <div className="brand">
        <svg className="shield" viewBox="0 0 24 24" aria-hidden="true">
          <path d="M12 2 21 5v7c0 5-4 8.5-9 10-5-1.5-9-5-9-10V5ZM12 7v5l3.5 2" />
        </svg>
        <div>
          <p className="brand-name">OPTIMUS SENTINEL</p>
          {version !== null && <p className="dim">Versi {version}</p>}
        </div>
      </div>
      <nav aria-label="Halaman">
        <ul>
          {links.map((link) => (
            <li key={link.page}>
              <a href={link.href} aria-current={link.page === page ? "page" : undefined}>
                <svg className="icon" viewBox="0 0 20 20" aria-hidden="true">
                  {link.icon}
                </svg>
                {link.label}
              </a>
            </li>
          ))}
        </ul>
      </nav>
      <LastRead drives={drives} intervalMinutes={intervalMinutes} />
    </header>
  )
}

const minute = 60_000

function LastRead({ drives, intervalMinutes }: Pick<Props, "drives" | "intervalMinutes">) {
  if (drives === null) return <p className="last-read">Terakhir dibaca: {NA}</p>
  const now = new Date()
  const times = drives.map((d) => d.last_read_at).filter((t) => t !== null)
  if (times.length === 0) return <p className="last-read">Terakhir dibaca: {ago(null, now)}</p>

  const usable = times.filter((t) => isUsableTime(t, now))
  if (usable.length === 0) {
    return (
      <Late text={`Terakhir dibaca: ${timeUnknown}`}>
        Waktu pembacaan lebih maju dari jam komputer ini. Periksa jam komputer.
      </Late>
    )
  }
  const newest = usable.reduce((a, b) => (Date.parse(a) >= Date.parse(b) ? a : b))
  const text = `Terakhir dibaca ${ago(newest, now)}`
  const limit = intervalMinutes === null ? null : 3 * intervalMinutes
  if (limit === null || now.getTime() - Date.parse(newest) <= limit * minute) return <p className="last-read">{text}</p>
  return (
    <Late text={text}>
      Lebih lama dari {count(limit)} menit. Service mungkin berhenti, atau semua drive sedang standby.
    </Late>
  )
}

function Late({ text, children }: { text: string; children: ReactNode }) {
  return (
    <div className="last-read">
      <p>{text}</p>
      <p className="late">
        <StatusIcon status="attention" />
        <span>{children}</span>
      </p>
    </div>
  )
}
