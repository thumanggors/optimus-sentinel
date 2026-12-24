import { act, cleanup, render, screen, within } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { App } from "../App"
import { api, drive, type Sample } from "../testdata"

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
  const [a, b] = within(screen.getByRole("region", { name: "Drive" })).getAllByRole("listitem")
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
      a: { temp_warn_c: 70, bytes_written: 85.3e12, media_errors: 0, error_log_entries: 3, crc_errors: 2, pending_sectors: 1 },
      b: { bytes_written: 0, media_errors: 0 },
      c: null,
    },
  })
  expect(text("Suhu")).toBe("SuhuModel a71 °Cdi atas ambang 70 °CModel b37 °CModel ctidak tersedia")
  expect(text("Data tertulis")).toBe("Data tertulisModel a85,3 TBModel b0 BModel ctidak tersedia")
  expect(text("Counter error")).toBe(
    "Counter errorModel a1Sektor pending, dan 2 counter lainModel b0di semua counter yang dilaporkanModel ctidak tersedia",
  )
})

test("only a temperature above the limit is marked", async () => {
  await open({
    drives: [drive({ id: "a", temperature_c: 70 }), drive({ id: "b", temperature_c: 71 }), drive({ id: "c", temperature_c: 90 })],
    metrics: { a: { temp_warn_c: 70 }, b: { temp_warn_c: 70 }, c: { temp_warn_c: 0 } },
  })
  const cards = within(screen.getByRole("region", { name: "Drive" })).getAllByRole("listitem")
  expect(cards.map((c) => c.textContent!.includes("di atas ambang"))).toEqual([false, true, false])
  expect(text("Suhu")).toContain("Model a70 °Cambang 70 °C")
})

test("details that cannot be read leave the rest in place", async () => {
  const fetch = api({ drives: [drive({ id: "a" })] })
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) =>
    path === "/api/drives/a" ? new Response('{"error":"kesalahan internal"}', { status: 500 }) : usual(path),
  )
  render(<App />)
  await pass(0)
  await pass(0)
  card("Model a")
  screen.getByText("kesalahan internal")
  expect(screen.queryByRole("region", { name: "Counter error" })).toBeNull()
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
