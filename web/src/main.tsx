import { StrictMode } from "react"
import { createRoot } from "react-dom/client"
import { ApiError, call, type Drive } from "./api"
import { start } from "./session"

const root = createRoot(document.getElementById("root")!)

function show(message: string) {
  root.render(
    <StrictMode>
      <main>
        <p>{message}</p>
      </main>
    </StrictMode>,
  )
}

async function open() {
  await start()
  try {
    const { drives } = await call<{ drives: Drive[] }>("GET", "/api/drives")
    show(`${drives.length} drive terbaca.`)
  } catch (error) {
    if (!(error instanceof ApiError)) throw error
    show(
      error.status === 401
        ? "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open."
        : error.message,
    )
  }
}

// Opening the dashboard in a tab that already shows it changes only the fragment,
// and the browser does not load the page again.
addEventListener("hashchange", () => {
  if (location.hash.startsWith("#code=")) void open()
})
void open()
