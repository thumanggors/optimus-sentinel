import { act, cleanup, render, screen, within } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { App } from "../App"
import { api, drive, limits, type Sample } from "../testdata"

const minute = 60_000
const forbidden = /\b(aman|sehat|optimal)\b|\u2014/i

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 24, 14, 5) })
  history.replaceState(null, "", "/")
  sessionStorage.clear()
})

afterEach(() => {
  expect(document.body.textContent).not.toMatch(forbidden)
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const minutesAgo = (n: number) => new Date(Date.now() - n * minute).toISOString()
const text = (name: string) => screen.getByRole("region", { name }).textContent
const card = (name: string) => within(screen.getByRole("region", { name: "Drive" })).getByRole("link", { name })
const cards = () => within(screen.getByRole("region", { name: "Drive" })).getAllByRole("listitem")
const rows = (name: string) => [...screen.getByRole("region", { name }).querySelectorAll("dl > div")].map((r) => r.textContent)
const lost = () => vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")))

async function open(sample: Sample) {
  const fetch = api(sample)
  render(<App />)
  await pass(0)
  await pass(0)
  return fetch
}

test("loading", async () => {
  vi.stubGlobal("fetch", () => new Promise(() => {}))
  render(<App />)
  await pass(0)
  expect(screen.getByText("Memuat data drive.").closest('[role="status"]')).not.toBeNull()
  expect(screen.queryByText(/Belum ada drive/)).toBeNull()
})

test("empty", async () => {
  await open({ drives: [] })
  screen.getByText("Belum ada drive yang terbaca.")
  screen.getByText(/setiap 15 menit/)
  screen.getByText("Tidak ada alert aktif")
  screen.getByText("Terakhir dibaca: belum pernah")
})

test("no connection from the start, until it is there", async () => {
  lost()
  render(<App />)
  await pass(0)
  screen.getByText("Tidak terhubung ke service Optimus Sentinel.")
  screen.getByText("Terakhir dibaca: tidak tersedia")
  screen.getByText("Jumlah alert tidak tersedia")
  api({ drives: [drive({ id: "a" })] })
  act(() => screen.getByRole("button", { name: "Coba lagi" }).click())
  await pass(0)
  card("Model a")
  screen.getByText("Tidak ada alert aktif") // everything is asked again, not only the drives
  screen.getByText("Versi 1.2.3")
})

test("a poll that the service refuses keeps the data as well", async () => {
  await open({ drives: [drive({ id: "a" })] })
  vi.stubGlobal("fetch", async () => new Response('{"error":"kesalahan internal, lihat log service"}', { status: 500 }))
  await pass(minute)
  screen.getByText("Data tidak bisa diperbarui (kesalahan internal, lihat log service), data terakhir dari 14.05")
  card("Model a")
})

test("a failed poll keeps the data and says how old it is", async () => {
  const sample = { drives: [drive({ id: "a" })], open: 1 }
  await open(sample)
  lost()
  await pass(minute)
  screen.getByText("Tidak terhubung ke service, data terakhir dari 14.05")
  card("Model a")
  screen.getByText("1 alert aktif, data lama")
  api(sample)
  await pass(minute)
  expect(screen.queryByText(/data terakhir dari/)).toBeNull()
})

test("the lowest score with its drive, status and confidence", async () => {
  await open({
    drives: [
      drive({ id: "good" }),
      drive({ id: "bad", score: 41, status: "elevated_risk", confidence: "medium" }),
      drive({ id: "usb", score: null, status: "unknown", confidence: "low", kind: "unknown", temperature_c: null }),
    ],
  })
  const gauge = text("Skor drive terendah")
  expect(gauge).toContain("41")
  expect(gauge).toContain("Model bad")
  expect(gauge).toContain("Risiko meningkat, pastikan backup")
  expect(gauge).toContain("Keyakinan sedang")
  expect(gauge).toContain("1 drive tidak bisa dinilai")
})

test("without any score the gauge shows no number", async () => {
  await open({ drives: [drive({ id: "usb", score: null, status: "unknown", confidence: null })] })
  const gauge = text("Skor drive terendah")
  expect(gauge).toContain("Tidak bisa dinilai")
  expect(gauge).not.toMatch(/\d/)
})

test("a card has all values, and says what is missing", async () => {
  await open({
    drives: [
      drive({ id: "a", score: 84, status: "attention", kind: "HDD", last_read_at: minutesAgo(5) }),
      drive({ id: "b/ c", model: null, score: null, status: "unknown", kind: "unknown", temperature_c: null, stale: true, last_read_at: null }),
    ],
  })
  const [b, a] = cards()
  for (const part of ["Model a", "HDD", "Perlu diperhatikan", "84", "37 °C", "5 menit lalu"]) expect(a!.textContent).toContain(part)
  expect(a!.textContent).not.toContain("Data usang")
  for (const part of ["Model tidak tersedia", "Jenis tidak tersedia", "Tidak bisa dinilai", "Skortidak tersedia", "Suhutidak tersedia", "belum pernah", "Data usang"])
    expect(b!.textContent).toContain(part)
  expect(within(b!).getByRole("link").getAttribute("href")).toBe("#/drive/b%2F%20c")
})

test("one value per drive at the bottom", async () => {
  await open({
    drives: [drive({ id: "a", temperature_c: 71 }), drive({ id: "b" }), drive({ id: "c", temperature_c: null })],
    metrics: {
      a: { bytes_written: 85.3e12, media_errors: 0, error_log_entries: 3, crc_errors: 2, pending_sectors: 1 },
      b: { bytes_written: 0, media_errors: 0 },
      c: null,
    },
    limits: { a: limits(70), b: limits(70, true) },
  })
  expect(rows("Suhu")).toEqual(["Model a71 °Cdi atas ambang drive 70 °C", "Model b37 °Cambang bawaan 70 °C", "Model ctidak tersedia"])
  expect(rows("Data tertulis")).toEqual(["Model a85,3 TB", "Model b0 B", "Model ctidak tersedia"])
  expect(rows("Counter error")).toEqual([
    "Model a1Sektor pending, dan 2 counter lain",
    "Model b0di semua counter yang dilaporkan",
    "Model ctidak tersedia",
  ])
})

test("only a temperature above the limit is marked", async () => {
  await open({
    drives: [drive({ id: "a", temperature_c: 70 }), drive({ id: "b", temperature_c: 71 }), drive({ id: "c", temperature_c: 56, kind: "HDD" })],
    limits: { a: limits(70), b: limits(70), c: limits(50, true) },
  })
  expect(cards().map((c) => /di atas ambang \w+ \d+ °C/.exec(c.textContent!)?.[0])).toEqual([
    undefined,
    "di atas ambang drive 70 °C",
    "di atas ambang bawaan 50 °C",
  ])
  expect(document.querySelectorAll(".hot")).toHaveLength(4)
  expect(rows("Suhu")).toEqual(["Model a70 °Cambang drive 70 °C", "Model b71 °Cdi atas ambang drive 70 °C", "Model c56 °Cdi atas ambang bawaan 50 °C"])
})

test("a failed reading, a sleeping drive and old data are marked wherever values are", async () => {
  await open({
    drives: [
      drive({ id: "a", last_status: "failed" }),
      drive({ id: "b", last_status: "standby" }),
      drive({ id: "c", stale: true, last_status: "failed" }),
      drive({ id: "d" }),
    ],
    metrics: { a: { bytes_written: 0 } },
  })
  const marks = (texts: (string | null)[]) =>
    texts.map((t) => ["Pembacaan terakhir gagal", "Sedang standby", "Data usang"].filter((m) => t!.includes(m)))
  const want = [["Pembacaan terakhir gagal"], ["Sedang standby"], ["Pembacaan terakhir gagal", "Data usang"], []]
  expect(marks(cards().map((c) => c.textContent))).toEqual(want)
  for (const panel of ["Suhu", "Data tertulis", "Counter error"]) expect(marks(rows(panel))).toEqual(want)
  // The gauge shows the first of them.
  const gauge = screen.getByRole("region", { name: "Skor drive terendah" })
  expect(gauge.textContent).toContain("Pembacaan terakhir gagal")
  expect(gauge.querySelector(".icon.read-failed")).not.toBeNull()
  expect(cards()[0]!.querySelector(".icon.read-failed")).not.toBeNull()
  expect(cards()[1]!.querySelector(".icon.read-failed")).toBeNull()
})

test("a drive that is not read any more is marked, although its last reading succeeded", async () => {
  const at = (n: number) => ({ last_read_at: minutesAgo(n) })
  await open({
    drives: [
      drive({ id: "a", ...at(46) }),
      drive({ id: "b", ...at(45) }),
      drive({ id: "c", ...at(500), last_status: "failed" }),
      drive({ id: "d", ...at(500), last_status: "standby" }),
      drive({ id: "e", ...at(5000), stale: true }),
      drive({ id: "f", ...at(-6) }),
      drive({ id: "g", ...at(-4) }),
    ],
  })
  const marks = (texts: (string | null)[]) => texts.map((t) => /Tidak terbaca lagi|Waktu tidak diketahui/.exec(t!)?.[0])
  const want = ["Tidak terbaca lagi", undefined, undefined, undefined, undefined, "Waktu tidak diketahui", undefined]
  expect(marks(cards().map((c) => c.textContent))).toEqual(want)
  for (const panel of ["Suhu", "Data tertulis", "Counter error"]) expect(marks(rows(panel))).toEqual(want)
  expect(text("Skor drive terendah")).toContain("Tidak terbaca lagi")
})

test("without a known interval no drive is said to be not read any more", async () => {
  await open({ drives: [drive({ id: "a", last_read_at: minutesAgo(600) }), drive({ id: "b", last_read_at: minutesAgo(-60) })], interval: null })
  expect(screen.queryByText("Tidak terbaca lagi")).toBeNull()
  expect(cards()[1]!.textContent).toContain("Waktu tidak diketahui")
})

test("the drives are ordered by risk everywhere", async () => {
  await open({
    drives: [drive({ id: "a" }), drive({ id: "b", score: null, status: "unknown" }), drive({ id: "c", score: 10, status: "critical" })],
  })
  const order = ["Model c", "Model b", "Model a"]
  expect(cards().map((c) => c.querySelector("h3")!.textContent)).toEqual(order)
  expect(rows("Suhu").map((r) => r!.slice(0, 7))).toEqual(order)
})

const refusing = (path: string, usual: (path: string) => Promise<Response>) =>
  vi.stubGlobal("fetch", async (p: string) =>
    p.startsWith(path) ? new Response('{"error":"kesalahan internal"}', { status: 500 }) : usual(p),
  )

test("details that cannot be read leave the rest in place", async () => {
  const usual = api({ drives: [drive({ id: "a" })] })
  refusing("/api/drives/a", usual)
  render(<App />)
  await pass(0)
  await pass(0)
  card("Model a")
  screen.getByText("kesalahan internal")
  expect(rows("Suhu")).toEqual(["Model aRincian tidak bisa dibaca37 °C"])
  expect(cards()[0]!.textContent).toContain("Rincian tidak bisa dibaca")
  expect(screen.queryByRole("region", { name: "Counter error" })).toBeNull()
})

test("the only drive keeps its details when they fail, marked as such", async () => {
  const usual = await open({ drives: [drive({ id: "a", temperature_c: 71 })], metrics: { a: { bytes_written: 1e12 } }, limits: { a: limits(70) } })
  refusing("/api/drives/a", usual)
  await pass(minute)
  const old = "Model aRincian tidak bisa diperbarui"
  expect(rows("Suhu")).toEqual([`${old}71 °Cdi atas ambang drive 70 °C`])
  expect(rows("Data tertulis")).toEqual([`${old}1 TB`])
  expect(cards()[0]!.textContent).toContain("Rincian tidak bisa diperbarui")
})

test("one drive without details does not take those of the others away", async () => {
  const usual = api({ drives: [drive({ id: "a" }), drive({ id: "b" })], metrics: { b: { bytes_written: 1e12, media_errors: 0 } }, limits: { b: limits(70) } })
  refusing("/api/drives/a", usual)
  render(<App />)
  await pass(0)
  await pass(0)
  const missing = "Model aRincian tidak bisa dibaca"
  expect(rows("Suhu")).toEqual([`${missing}37 °C`, "Model b37 °Cambang drive 70 °C"])
  expect(rows("Data tertulis")).toEqual([`${missing}tidak tersedia`, "Model b1 TB"])
  expect(rows("Counter error")[0]).toBe(`${missing}tidak tersedia`)
  expect(cards().map((c) => c.textContent!.includes("Rincian tidak bisa dibaca"))).toEqual([true, false])
})

test("a drive whose details fail later keeps the previous ones, marked as such", async () => {
  const sample = {
    drives: [drive({ id: "a", temperature_c: 71 }), drive({ id: "b" })],
    metrics: { a: { bytes_written: 1e12, media_errors: 4 }, b: { bytes_written: 2e12, media_errors: 0 } },
    limits: { a: limits(70), b: limits(70) },
  }
  const usual = await open(sample)
  refusing("/api/drives/a", usual)
  for (const _ of [1, 2]) {
    await pass(minute)
    const old = "Model aRincian tidak bisa diperbarui"
    expect(rows("Suhu")).toEqual([`${old}71 °Cdi atas ambang drive 70 °C`, "Model b37 °Cambang drive 70 °C"])
    expect(rows("Data tertulis")).toEqual([`${old}1 TB`, "Model b2 TB"])
    expect(rows("Counter error")[0]).toBe(`${old}4Kesalahan media`)
    expect(cards()[0]!.textContent).toContain("di atas ambang")
  }
  // Another drive starts the details over, but what is known of this one stays.
  refusing("/api/drives/a", api({ ...sample, drives: [...sample.drives, drive({ id: "c" })] }))
  await pass(minute)
  await pass(0)
  expect(rows("Data tertulis")).toEqual(["Model aRincian tidak bisa diperbarui1 TB", "Model b2 TB", "Model ctidak tersedia"])
  api(sample)
  await pass(minute)
  await pass(0)
  expect(screen.queryByText(/Rincian tidak bisa/)).toBeNull()
})

test("details older than the list have a notice of their own", async () => {
  const usual = api({ drives: [drive({ id: "a" })] })
  render(<App />)
  await pass(0)
  await pass(0)
  refusing("/api/drives/a", usual)
  await pass(minute)
  screen.getByText(/^Data tidak bisa diperbarui .* 14\.05$/)
  lost()
  await pass(minute)
  screen.getByText("Tidak terhubung ke service, data terakhir dari 14.06")
  screen.getByText("Tidak terhubung ke service, data terakhir dari 14.05")
})

test("one notice when list and details are of the same age", async () => {
  await open({ drives: [drive({ id: "a" })] })
  lost()
  await pass(minute)
  expect(screen.getAllByText(/data terakhir dari/)).toHaveLength(1)
})

test("trying again says that it runs, and that it failed again", async () => {
  lost()
  render(<App />)
  await pass(0)
  const button = screen.getByRole("button", { name: "Coba lagi" })
  const said = () => screen.getByText("Tidak terhubung ke service Optimus Sentinel.").closest('[role="status"]')!.textContent
  expect(said()).not.toContain("Masih gagal")
  vi.stubGlobal("fetch", () => new Promise(() => {}))
  act(() => button.click())
  expect(said()).toContain("Mencoba lagi")
  expect(button.getAttribute("aria-disabled")).toBe("true")
  await pass(10_000) // the time limit of a request
  expect(said()).toContain("Masih gagal, dicoba pukul 14.05.10.")
  expect(button.getAttribute("aria-disabled")).toBe("false")
})

test.each([
  [0, 0, "Tidak ada alert aktif"],
  [2, 1, "3 alert aktif"],
  [499, 1, "500 alert aktif"],
  [700, 0, "500+ alert aktif"],
  [700, 3, "503+ alert aktif"],
])("%d open and %d acknowledged alerts", async (opened, acknowledged, label) => {
  await open({ drives: [], open: opened, acknowledged })
  screen.getByText(label)
})

test.each([
  ["open", 2, "Sedikitnya 1 alert aktif"],
  ["acknowledged", 2, "Sedikitnya 2 alert aktif"],
  ["acknowledged", 0, "Jumlah alert tidak tersedia"],
])("only the %s alerts cannot be read", async (state, opened, label) => {
  refusing(`/api/alerts?state=${state}`, api({ drives: [], open: opened, acknowledged: 1 }))
  render(<App />)
  await pass(0)
  await pass(0)
  screen.getByText(label)
})

test("a reading from the future is not the newest", async () => {
  await open({ drives: [drive({ id: "a", last_read_at: minutesAgo(-60) }), drive({ id: "b", last_read_at: minutesAgo(50) })] })
  screen.getByText("Terakhir dibaca 50 menit lalu")
  screen.getByText(/Lebih lama dari 45 menit/)
  expect(cards()[0]!.textContent).toContain("waktu tidak diketahui")
})

test("no usable time at all is a warning, also without a known interval", async () => {
  await open({ drives: [drive({ id: "a", last_read_at: minutesAgo(-60) }), drive({ id: "b", last_read_at: null })], interval: null })
  screen.getByText("Terakhir dibaca: waktu tidak diketahui")
  screen.getByText(/Periksa jam komputer/)
})

test("last read is the newest of all drives", async () => {
  await open({
    drives: [drive({ id: "a", last_read_at: minutesAgo(90) }), drive({ id: "b", last_read_at: minutesAgo(5) }), drive({ id: "c", last_read_at: null })],
  })
  screen.getByText("Terakhir dibaca 5 menit lalu")
  expect(screen.queryByText(/Lebih lama dari/)).toBeNull()
})

test.each([
  [45, 15, false],
  [46, 15, true],
  [46, 60, false],
  [600, null, false], // the interval is not known
])("read %d minutes ago at an interval of %s: warning %s", async (age, interval, warned) => {
  await open({ drives: [drive({ id: "a", last_read_at: minutesAgo(age) })], interval })
  expect(screen.queryByText(/Lebih lama dari/) !== null).toBe(warned)
})

test.each([
  [2, 0, "#/alerts?state=open"],
  [0, 3, "#/alerts?state=acknowledged"],
  [2, 3, "#/alerts"], // the filter takes one state only
  [0, 0, "#/alerts"],
])("%d open and %d acknowledged alerts link to %s", async (opened, acknowledged, href) => {
  await open({ drives: [], open: opened, acknowledged })
  expect(screen.getByRole("link", { name: /alert aktif/ }).getAttribute("href")).toBe(href)
})
