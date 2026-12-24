import { useEffect, useRef, useState } from "react"
import type { Drive, Settings, Status } from "./api"
import { Loading } from "./components/StateView"
import { Sidebar } from "./components/Sidebar"
import { Interval } from "./components/Status"
import { DrivePage } from "./pages/Drive"
import { Overview } from "./pages/Overview"
import { Temperature } from "./pages/Temperature"
import { pollEvery, usePoll } from "./poll"
import { parseRoute, type Route } from "./route"
import { start } from "./session"

const isCode = (hash: string) => hash.startsWith("#code=")

export function App() {
  const [route, setRoute] = useState<Route>(() => parseRoute(isCode(location.hash) ? "" : location.hash))
  const [opened, setOpened] = useState(0) // counts the sessions; 0 = not yet

  useEffect(() => {
    let latest = 0
    const open = async () => {
      const mine = ++latest
      await start()
      if (mine !== latest) return // a newer one has taken over
      setRoute(parseRoute(location.hash))
      setOpened((n) => n + 1)
    }
    // Opening the dashboard in a tab that already shows it changes only the
    // fragment, and the browser does not load the page again.
    const onHash = () => (isCode(location.hash) ? void open() : setRoute(parseRoute(location.hash)))
    addEventListener("hashchange", onHash)
    void open()
    return () => {
      latest++
      removeEventListener("hashchange", onHash)
    }
  }, [])

  // The key makes every page ask again with the new session.
  if (opened > 0) return <Dashboard key={opened} route={route} />
  return (
    <main>
      <Loading text="Memuat dashboard." />
    </main>
  )
}

function Dashboard({ route }: { route: Route }) {
  const drives = usePoll<{ drives: Drive[] }>("/api/drives", pollEvery)
  const settings = usePoll<Settings>("/api/settings", pollEvery)
  const status = usePoll<Status>("/api/status", pollEvery)

  const interval = settings.data?.interval_minutes ?? null
  const reload = () => [drives, settings, status].forEach((poll) => poll.reload())

  // A new page starts at its top, also for the keyboard and for screen readers.
  const main = useRef<HTMLElement>(null)
  const shown = useRef(route)
  useEffect(() => {
    if (shown.current === route) return
    shown.current = route
    main.current!.focus({ preventScroll: true })
    document.documentElement.scrollTop = 0
  }, [route])

  return (
    <div className="app">
      <Sidebar
        page={route.page}
        version={status.data?.version ?? null}
        drives={drives.data?.drives ?? null}
        intervalMinutes={interval}
      />
      <main ref={main} tabIndex={-1}>
        <Interval value={interval}>{page()}</Interval>
      </main>
    </div>
  )

  function page() {
    switch (route.page) {
      case "overview":
        return <Overview drives={{ ...drives, reload }} intervalMinutes={interval} />
      case "drive":
        return <DrivePage key={route.id} id={route.id} />
      case "temperature":
        return <Temperature drives={{ ...drives, reload }} intervalMinutes={interval} />
      case "alerts":
        return <Placeholder title="Riwayat alert" />
      case "settings":
        return <Placeholder title="Pengaturan" />
      case "missing":
        return (
          <>
            <h1>Halaman tidak ditemukan</h1>
            <p>
              <a href="#/">Buka Ringkasan</a>
            </p>
          </>
        )
    }
  }
}

// Until the page is built.
function Placeholder({ title }: { title: string }) {
  return (
    <>
      <h1>{title}</h1>
      <p>Halaman ini belum tersedia di versi ini.</p>
    </>
  )
}
