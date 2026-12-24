import { useEffect, useRef, useState } from "react"
import type { Drive, Settings, Status } from "./api"
import { Loading } from "./components/StateView"
import { Sidebar } from "./components/Sidebar"
import { Interval } from "./components/Status"
import { Alerts } from "./pages/Alerts"
import { DrivePage } from "./pages/Drive"
import { Overview } from "./pages/Overview"
import { SettingsPage } from "./pages/Settings"
import { Temperature } from "./pages/Temperature"
import { pollEvery, usePoll } from "./poll"
import { driveHref, parseRoute, type Route } from "./route"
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

  // A new page starts at its top, also for the keyboard and for screen readers. A
  // filter does not make a new page.
  const main = useRef<HTMLElement>(null)
  const place = route.page === "drive" ? driveHref(route.id) : route.page
  const shown = useRef(place)
  useEffect(() => {
    if (shown.current === place) return
    shown.current = place
    main.current!.focus({ preventScroll: true })
    document.documentElement.scrollTop = 0
  }, [place])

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
        return <Alerts filter={route} drives={{ ...drives, reload }} />
      case "settings":
        return <SettingsPage settings={{ ...settings, reload }} status={status} />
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
