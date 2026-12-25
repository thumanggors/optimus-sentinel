import { act, cleanup, render, screen, within } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { App } from "../App"
import { alert, api, drive, type Sample } from "../testdata"

const minute = 60_000

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 24, 14, 5) })
  history.replaceState(null, "", "/#/alerts")
  sessionStorage.clear()
})

afterEach(() => {
  expect(document.body.textContent).not.toMatch(/\b(aman|sehat|optimal)\b|\u2014/i)
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const main = () => within(screen.getByRole("main"))
const rows = () => screen.queryAllByRole("listitem").filter((e) => e.classList.contains("alert"))
const click = async (e: HTMLElement) => {
  act(() => {
    e.focus()
    e.click()
  })
  await pass(0)
  await pass(1) // jsdom follows a link a bit later
}
const mark = (row: HTMLElement | undefined) => within(row!).getByRole("button", { name: "Tandai sudah dilihat" })
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })

async function open(sample: Partial<Sample>) {
  const fetch = api({ drives: [drive({ id: "a" })], ...sample })
  render(<App />)
  await pass(0)
  await pass(0)
  return fetch
}

// answering replaces the answer to requests whose path has the text in it.
function answering(part: string, answer: () => Response | Promise<Response>, usual: (path: string, init?: RequestInit) => Promise<Response>) {
  const fetch = vi.fn(async (path: string, init?: RequestInit) => (path.includes(part) ? answer() : usual(path, init)))
  vi.stubGlobal("fetch", fetch)
  return fetch
}

const asked = (fetch: { mock: { calls: unknown[][] } }) =>
  fetch.mock.calls.map(([path]) => path as string).filter((path) => path.startsWith("/api/alerts?"))

test("an alert has its severity, state, drive and times as text", async () => {
  const at = (day: number, hour: number) => new Date(2026, 11, day, hour, 30).toISOString()
  await open({
    drives: [drive({ id: "a/1" }), drive({ id: "b", model: null })],
    alerts: [
      alert({ id: 3, device_id: "a/1", severity: "critical", message: "Skor kesehatan 30, di bawah 40", opened_at: at(20, 9), last_notified_at: at(24, 9) }),
      alert({ id: 2, device_id: "b", state: "acknowledged", opened_at: at(19, 9), last_notified_at: null }),
      alert({ id: 1, device_id: "gone", severity: "info", state: "resolved", opened_at: at(18, 9), resolved_at: at(18, 10), last_notified_at: at(18, 9) }),
    ],
  })
  const [first, second, third] = rows().map((r) => r.textContent)
  for (const part of ["Kritis", "Terbuka", "Skor kesehatan 30, di bawah 40", "Model a/1", "Dibuka20 Des 2026, 09.30", "Selesaibelum", "Terakhir masuk antrean notifikasi24 Des 2026, 09.30"])
    expect(first).toContain(part)
  for (const part of ["Peringatan", "Sudah dilihat", "Model tidak tersedia", "Terakhir masuk antrean notifikasibelum pernah"]) expect(second).toContain(part)
  for (const part of ["Info", "Drive tidak dikenal", "Selesai18 Des 2026, 10.30"]) expect(third).toContain(part)
  expect(within(rows()[0]!).getByRole("link").getAttribute("href")).toBe("#/drive/a%2F1")
  expect(within(rows()[2]!).queryByRole("link")).toBeNull()
  for (const row of rows()) expect(row.querySelectorAll(".alert-marks svg")).toHaveLength(2)
  expect(screen.getAllByRole("button", { name: "Tandai sudah dilihat" })).toHaveLength(1)
})

test("a time from a wrong clock is not shown as a real one", async () => {
  await open({ alerts: [alert({ id: 1, opened_at: "2030-01-01T00:00:00Z" })] })
  expect(rows()[0]!.textContent).toContain("Dibukawaktu tidak diketahui")
})

test("without the list of drives no drive is called unknown", async () => {
  const usual = api({ drives: [], alerts: [alert({ id: 1 })] })
  answering("/api/drives", () => json(500, { error: "x" }), usual)
  render(<App />)
  await pass(0)
  await pass(0)
  expect(rows()[0]!.textContent).toContain("Nama drive tidak tersedia")
  expect(rows()[0]!.textContent).not.toContain("tidak dikenal")
})

test("empty, with and without a filter", async () => {
  await open({ alerts: [] })
  main().getByText("Belum ada alert.")
  await click(main().getByRole("link", { name: "Kritis" }))
  main().getByText("Tidak ada alert yang cocok dengan filter.")
  expect(main().queryByText("Belum ada alert.")).toBeNull()
})

test("the filter is in the address and is sent to the API", async () => {
  const fetch = await open({
    alerts: [alert({ id: 3, severity: "critical" }), alert({ id: 2 }), alert({ id: 1, severity: "critical", state: "resolved" })],
  })
  expect(asked(fetch)).toEqual(["/api/alerts?limit=101"])
  const link = main().getByRole("link", { name: "Kritis" })
  await click(link)
  expect(location.hash).toBe("#/alerts?severity=critical")
  expect(document.activeElement).toBe(link) // it is the same page
  expect(rows()).toHaveLength(2)
  await click(main().getByRole("link", { name: "Terbuka" }))
  expect(location.hash).toBe("#/alerts?severity=critical&state=open")
  expect(asked(fetch).at(-1)).toBe("/api/alerts?severity=critical&state=open&limit=101")
  expect(rows()).toHaveLength(1)
  const chosen = () => main().getAllByRole("link").filter((l) => l.getAttribute("aria-current") === "true").map((l) => l.textContent)
  expect(chosen()).toEqual(["Kritis", "Terbuka"])
})

test("a filter in the address is used from the start, and nonsense is no filter", async () => {
  history.replaceState(null, "", "/#/alerts?severity=<b>&state=resolved&limit=1")
  const fetch = await open({ alerts: [alert({ id: 1 })] })
  expect(asked(fetch)).toEqual(["/api/alerts?state=resolved&limit=101"])
  main().getByText("Tidak ada alert yang cocok dengan filter.")
})

test("marking an alert as seen", async () => {
  const fetch = await open({ alerts: [alert({ id: 7 }), alert({ id: 6 })] })
  await click(mark(rows()[0]))
  expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST").map(([path]) => path)).toEqual(["/api/alerts/7/ack"])
  expect(rows()[0]!.textContent).toContain("Sudah dilihat")
  expect(within(rows()[0]!).queryByRole("button")).toBeNull()
  expect(document.activeElement).toBe(rows()[0])
  mark(rows()[1])
  screen.getByText("Ditandai sudah dilihat: Alert 7")
})

test("when the filter takes the marked alert away, the focus goes to its neighbour", async () => {
  history.replaceState(null, "", "/#/alerts?state=open")
  await open({ alerts: [alert({ id: 7 }), alert({ id: 6 })] })
  await click(mark(rows()[0]))
  expect(rows().map((r) => r.textContent!.includes("Alert 6"))).toEqual([true])
  expect(document.activeElement).toBe(rows()[0])
  await click(mark(rows()[0]))
  main().getByText("Tidak ada alert yang cocok dengan filter.")
  expect(document.activeElement).toBe(screen.getByText("Ditandai sudah dilihat: Alert 6"))
})

test("an alert that opens again after it was marked has its button back", async () => {
  const usual = await open({ alerts: [alert({ id: 7 })] })
  await click(mark(rows()[0]))
  answering("/api/alerts?", () => json(200, { alerts: [alert({ id: 7, message: "Lebih buruk" })] }), usual)
  await pass(minute)
  expect(rows()[0]!.textContent).toContain("Terbuka")
  mark(rows()[0])
})

test("a marked alert stays marked when the list cannot be read again", async () => {
  const usual = await open({ alerts: [alert({ id: 7 })] })
  answering("/api/alerts?", () => Promise.reject(new TypeError("Failed to fetch")), usual)
  await click(mark(rows()[0]))
  expect(rows()[0]!.textContent).toContain("Sudah dilihat")
  screen.getByText(/^Tidak terhubung ke service, data terakhir dari 14\.05$/)
})

test("a failed mark gives the button back with the reason", async () => {
  const usual = await open({ alerts: [alert({ id: 7 }), alert({ id: 6 })] })
  let release!: (r: Response) => void
  const fetch = answering("/ack", () => new Promise((done) => (release = done)), usual)
  const button = mark(rows()[0])
  await click(button)
  expect(button.getAttribute("aria-disabled")).toBe("true")
  await click(button) // sends nothing more
  expect(fetch.mock.calls.filter(([path]) => path.includes("/ack"))).toHaveLength(1)
  release(json(500, { error: "kesalahan internal, lihat log service" }))
  await pass(0)
  expect(mark(rows()[0])).toBe(button)
  expect(button.getAttribute("aria-disabled")).toBe("false")
  expect(document.activeElement).toBe(button)
  expect(within(rows()[0]!).getByRole("alert").textContent).toBe("kesalahan internal, lihat log service")
  expect(rows()[0]!.textContent).toContain("Terbuka")
})

test.each([409, 404])("an alert that is not open any more (%d) reads the list again", async (status) => {
  const usual = await open({ alerts: [alert({ id: 7 })] })
  const fetch = vi.fn(async (path: string, init?: RequestInit) => {
    if (path.includes("/ack")) return json(status, { error: "alert tidak berstatus open" })
    if (path.startsWith("/api/alerts?")) return json(200, { alerts: [alert({ id: 7, state: "resolved", resolved_at: "2026-12-24T03:00:00Z" })] })
    return usual(path, init)
  })
  vi.stubGlobal("fetch", fetch)
  await click(mark(rows()[0]))
  expect(asked(fetch)).toHaveLength(1)
  expect(within(rows()[0]!).queryByRole("button")).toBeNull()
  screen.getByText("Alert itu tidak terbuka lagi. Daftar sudah diminta ulang.")
  expect(document.activeElement).toBe(rows()[0])
})

const many = (n: number) => Array.from({ length: n }, (_, i) => alert({ id: n - i, state: "resolved" }))

test("exactly one page has nothing more to load", async () => {
  await open({ alerts: many(100) })
  expect(rows()).toHaveLength(100)
  expect(screen.queryByRole("button", { name: /Muat/ })).toBeNull()
})

test("older alerts are announced and can be loaded, up to 500", async () => {
  const usual = await open({ alerts: many(600) })
  expect(rows()).toHaveLength(100)
  main().getByText(/Masih ada alert yang lebih lama/)
  const button = screen.getByRole("button", { name: "Muat sampai 500 alert" })

  const fetch = answering("/api/alerts?", () => json(500, { error: "kesalahan internal" }), usual)
  await click(button)
  expect(asked(fetch)).toEqual(["/api/alerts?limit=500"])
  expect(rows()).toHaveLength(100)
  expect(button.getAttribute("aria-disabled")).toBe("false")
  screen.getByText(/^Data tidak bisa diperbarui/)

  vi.stubGlobal("fetch", usual)
  await click(button)
  expect(rows()).toHaveLength(500)
  expect(document.activeElement).toBe(rows()[100])
  expect(screen.queryByRole("button", { name: /Muat/ })).toBeNull()
  main().getByText(/Yang lebih lama tidak dimuat/)
})

test("loading, and a lost connection", async () => {
  vi.stubGlobal("fetch", () => new Promise(() => {}))
  render(<App />)
  await pass(0)
  main().getByText("Memuat alert.")
  expect(main().queryByText("Belum ada alert.")).toBeNull()
  await pass(10_000)
  main().getByText("Tidak terhubung ke service Optimus Sentinel.")
  api({ drives: [drive({ id: "a" })], alerts: [alert({ id: 1 })] })
  await click(main().getByRole("button", { name: "Coba lagi" }))
  expect(rows()[0]!.textContent).toContain("Model a")
})

test("it is said what marking does", async () => {
  await open({ alerts: [] })
  // Which alerts open again follows from the values in internal/alert and internal/scoring.
  expect(document.querySelector(".about")!.textContent).toBe(
    "Alert kritis yang terbuka diingatkan lagi setiap 24 jam, sampai ditandai sudah dilihat. Tanda itu tidak menyelesaikan masalahnya: " +
      "alert selesai sendiri setelah tiga pembacaan normal berturut-turut. Alert yang sudah dilihat hanya terbuka lagi bila jumlah kesalahannya " +
      "naik atau cadangan NVMe makin jauh di bawah ambang. Skor yang turun lagi atau suhu yang naik lagi tidak membukanya, tetapi " +
      "saat baru menjadi kritis muncul alert baru.",
  )
})

const driveRequests = (fetch: { mock: { calls: unknown[][] } }) => fetch.mock.calls.filter(([path]) => path === "/api/drives").length

test("a drive missing from the list is looked for once more before it is called unknown", async () => {
  const usual = api({ drives: [], alerts: [alert({ id: 2, device_id: "new" }), alert({ id: 1, device_id: "gone" })] })
  let release!: (r: Response) => void
  let asked = 0
  const fetch = vi.fn((path: string, init?: RequestInit) => {
    if (path !== "/api/drives" || ++asked !== 2) return usual(path, init)
    return new Promise<Response>((done) => (release = done))
  })
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  await pass(0)
  await pass(0)
  expect(rows().map((r) => /Memuat nama drive|tidak dikenal/.exec(r.textContent!)?.[0])).toEqual(["Memuat nama drive", "Memuat nama drive"])
  release(json(200, { drives: [drive({ id: "new" })] }))
  await pass(0)
  expect(rows()[0]!.textContent).toContain("Model new")
  expect(rows()[1]!.textContent).toContain("Drive tidak dikenal")
  await pass(0)
  expect(driveRequests(fetch)).toBe(2) // not once more for each
})

test("a drive missing from an old list is not called unknown", async () => {
  const sample = { drives: [drive({ id: "a" })], alerts: [alert({ id: 1 })] }
  await open(sample)
  const usual = api({ ...sample, alerts: [alert({ id: 2, device_id: "new" }), alert({ id: 1 })] })
  answering("/api/drives", () => json(500, { error: "x" }), usual)
  await pass(minute)
  await pass(0)
  expect(rows()[0]!.textContent).toContain("Nama drive tidak tersedia")
  expect(rows()[1]!.textContent).toContain("Model a") // a name does not get old
})
