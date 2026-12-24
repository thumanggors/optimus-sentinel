import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import type { Assessment, Point, Wear } from "../api"
import { App } from "../App"
import { api, drive, limits, point, type Sample } from "../testdata"
import { drawn } from "../testsetup"

const minute = 60_000
const hour = 60 * minute
const forbidden = /\b(aman|sehat|optimal)\b|\u2014/i

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 24, 14, 5) })
  sessionStorage.clear()
})

afterEach(() => {
  expect(document.body.textContent).not.toMatch(forbidden)
  cleanup()
  expect(drawn).toEqual([]) // nothing is left behind
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const text = (name: string) => screen.getByRole("region", { name }).textContent!
const press = (name: string) => act(async () => screen.getByRole("button", { name }).click())
const figure = (title: string) => screen.getByRole("heading", { level: 3, name: title }).parentElement!.textContent!
const at = (msAgo: number) => new Date(Date.now() - msAgo).toISOString()

async function open(sample: Sample, id = "a") {
  history.replaceState(null, "", `/#/drive/${encodeURIComponent(id)}`)
  const fetch = api(sample)
  render(<App />)
  for (const _ of [1, 2, 3]) await pass(0)
  return fetch
}

const noWear: Wear = { available: false, over_five_years: false, min_days: null, max_days: null, method: null, reason: "Riwayat keausan belum mencakup 30 hari" }
const assessment = (x: Partial<Assessment> = {}): Assessment => ({
  assessed_at: at(5 * minute),
  score: 100,
  status: "no_issues",
  confidence: "medium",
  stale: false,
  reasons: [],
  wear: noWear,
  ruleset_version: "1",
  ...x,
})
const one = (x: Partial<Assessment> | null, rest: Partial<Sample> = {}): Sample => ({
  drives: [drive({ id: "a" })],
  metrics: { a: {} },
  details: { a: { assessment: x && assessment(x) } },
  ...rest,
})
const points = (n: number, make: (i: number) => Partial<Point>, every = 15 * minute) =>
  Array.from({ length: n }, (_, i) => point({ taken_at: at((n - 1 - i) * every), ...make(i) }))

test("an unknown drive", async () => {
  const fetch = await open({ drives: [] }, "a/../b ?x")
  screen.getByRole("heading", { level: 1, name: "Drive tidak ditemukan" })
  expect(within(screen.getByRole("main")).getByRole("link", { name: "Buka Ringkasan" }).getAttribute("href")).toBe("#/")
  expect(fetch.mock.calls.map(([path]) => path)).toContain("/api/drives/a%2F..%2Fb%20%3Fx")
})

test("score, reasons with what they cost, and confidence", async () => {
  await open(
    one({
      score: 25,
      status: "critical",
      reasons: [
        { rule_id: "spare_below_threshold", message: "Cadangan NVMe 8% di bawah ambang 10% (skor maksimum 25)", penalty: null, cap: 25 },
        { rule_id: "media_errors", message: "Kesalahan media: 37 (penalti 10), tidak dilaporkan pada pembacaan terbaru", penalty: 10, cap: null },
      ],
    }),
  )
  expect(text("Skor")).toMatch(/25.*Kritis, backup sekarang.*Keyakinan sedang, dinilai 5 menit lalu/)
  const reasons = within(screen.getByRole("region", { name: "Alasan skor" })).getAllByRole("listitem")
  expect(reasons.map((r) => [...r.children].map((c) => c.textContent))).toEqual([
    ["Cadangan NVMe 8% di bawah ambang 10%", "skor maksimum 25"],
    ["Kesalahan media: 37, tidak dilaporkan pada pembacaan terbaru", "penalti 10"],
  ])
})

test("no reasons, no score, no assessment are three things", async () => {
  await open(one({}))
  expect(text("Alasan skor")).toContain("Tidak ada aturan yang mengurangi skor")
  cleanup()
  await open(one({ score: null, status: "unknown" }))
  expect(text("Alasan skor")).toContain("tidak melaporkan metrik yang dibutuhkan")
  expect(text("Skor")).toContain("Tidak bisa dinilai")
  expect(text("Skor")).not.toMatch(/100/)
  cleanup()
  await open({ ...one(null), metrics: {} })
  expect(text("Alasan skor")).toContain("Belum ada pembacaan yang berhasil")
})

test.each<[string, Partial<Wear>, string]>([
  ["a range", { available: true, min_days: 1200, max_days: 1500, method: "percentage_used" }, "1.200 sampai 1.500 hari"],
  ["a long one", { available: true, over_five_years: true, min_days: 4000, max_days: 7000, method: "tbw" }, "Lebih dari 5 tahun"],
  ["none", {}, "Belum bisa diperkirakanRiwayat keausan belum mencakup 30 hari."],
])("wear: %s", async (_, wear, want) => {
  await open(one({ wear: { ...noWear, ...wear } }))
  expect(text("Perkiraan keausan")).toContain(want)
})

test("a HDD has no wear and no TBW rating", async () => {
  await open({ ...one({}), drives: [drive({ id: "a", kind: "HDD" })] })
  expect(text("Perkiraan keausan")).toContain("Tidak ada perkiraan untuk HDD")
  expect(screen.queryByRole("textbox")).toBeNull()
})

test("all metrics and the identity, with what is missing", async () => {
  await open({
    ...one({}, { limits: { a: limits(70) } }),
    drives: [drive({ id: "a", temperature_c: 71 })],
    metrics: { a: { bytes_written: 85.3e12, media_errors: 0, smart_passed: false, critical_warning: 1, power_on_hours: 8911 } },
    details: { a: { assessment: assessment(), device: { serial: "S-1", capacity_bytes: 1e12, weak_identity: true } } },
  })
  expect(text("Suhu dan keausan")).toMatch(/Suhu71 °C di atas ambang drive 70 °C.*Keausan terpakaitidak tersedia/)
  expect(text("Pemakaian")).toMatch(/Data tertulis85,3 TB.*Data dibacatidak tersedia.*Waktu menyala8\.911 jam/)
  expect(text("SMART dan counter error")).toMatch(/gagal.*Peringatan kritis NVMe0x01Kesalahan media0.*Sektor pendingtidak tersedia/)
  expect(text("Identitas")).toMatch(/Nomor seriS-1Firmwaretidak tersedia.*Kapasitas1 TB.*tidak punya identitas yang pasti unik/)
})

test("what keeps the values from being current is said at the top", async () => {
  await open({ ...one({ stale: true }), drives: [drive({ id: "a", last_status: "failed" })] })
  const head = document.querySelector(".page-head")!.textContent
  expect(head).toMatch(/Pembacaan terakhir gagal.*Data usang/)
  vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")))
  await pass(minute)
  screen.getByText("Tidak terhubung ke service, data terakhir dari 14.05")
  expect(text("Identitas")).toContain("Model a")
})

const field = () => screen.getByRole<HTMLInputElement>("textbox", { name: "Rating TBW (TB)" })
const enter = async (value: string) => {
  fireEvent.change(field(), { target: { value } })
  await press("Simpan rating")
  await pass(0)
}
const sent = (fetch: ReturnType<typeof api>) => fetch.mock.calls.filter(([, init]) => init?.method === "PUT").map(([path, init]) => [path, init!.body])

test("the rating is sent in bytes, and empty as null", async () => {
  const fetch = await open(one({}), "a")
  await enter("300")
  screen.getByText("Tersimpan: 300 TB. Berlaku mulai penilaian berikutnya.")
  await enter("1,5")
  await enter(" ")
  screen.getByText("Rating dikosongkan. Berlaku mulai penilaian berikutnya.")
  expect(sent(fetch)).toEqual([
    ["/api/drives/a/rating", '{"rating_tbw_bytes":300000000000000}'],
    ["/api/drives/a/rating", '{"rating_tbw_bytes":1500000000000}'],
    ["/api/drives/a/rating", '{"rating_tbw_bytes":null}'],
  ])
})

test.each(["0", "abc"])("rating %j is refused before it is sent", async (value) => {
  const fetch = await open(one({}))
  await enter(value)
  expect(screen.getByRole("alert").textContent).toContain("Isi angka di atas 0")
  expect(field().getAttribute("aria-invalid")).toBe("true")
  expect(field().getAttribute("aria-describedby")!.split(" ")).toContain(screen.getByRole("alert").id)
  expect(sent(fetch)).toEqual([])
})

test("the stored rating is shown, and a refusal of the service is next to the field", async () => {
  const sample = one({})
  sample.details!.a!.device = { rating_tbw_bytes: 600.5e12 }
  await open(sample)
  expect(field().value).toBe("600,5")
  vi.stubGlobal("fetch", async () => new Response('{"error":"kesalahan internal, lihat log service"}', { status: 500 }))
  await enter("700")
  expect(screen.getByRole("alert").textContent).toBe("kesalahan internal, lihat log service")
  expect(field().value).toBe("700")
})

const historyCalls = (fetch: ReturnType<typeof api>) => fetch.mock.calls.map(([path]) => path).filter((p) => p.includes("/history"))

test("charts with their summary, and metrics that the drive does not report", async () => {
  await open(
    one(
      {},
      {
        limits: { a: { warn_c: 70, crit_c: 80, default: false, crit_default: true } },
        histories: { a: points(6, (i) => ({ temperature_c: [40, 75, 30, 50, 45, 41][i]!, media_errors: i, crc_errors: 7 })) },
      },
    ),
  )
  const heat = figure("Suhu")
  expect(heat).toMatch(/ambang drive 70 °C.*batas kritis \(ambang bawaan\) 80 °C/)
  expect(heat).toMatch(/Terbaru41 °C 24 Des, 14\.05Terendah30 °CTertinggi75 °C di atas ambang drive 70 °C/)
  expect(figure("Data tertulis per hari")).toContain("Data tertulis tidak dilaporkan drive ini.")
  expect(figure("Keausan terpakai")).toContain("Keausan terpakai tidak dilaporkan drive ini.")
  expect(figure("Kesalahan media")).toMatch(/Terbaru5 .*Terendah0Tertinggi5/)
  expect(figure("Counter error lain")).toMatch(/Kesalahan CRC7 tidak berubah sampai 24 Des, 14\.05Yang tidak dilaporkan drive ini: .*Sektor pending.*/)
  expect(drawn).toHaveLength(2)
  expect(drawn[0]!.data[1]).toEqual([40, 75, 30, 50, 45, 41])
})

test("without a successful reading no metric is said to be unreported", async () => {
  await open(one({}, { histories: { a: points(3, () => ({ status: "standby" })) } }))
  for (const title of ["Suhu", "Data tertulis per hari", "Counter error"]) {
    expect(figure(title)).toContain("Tidak ada pembacaan yang berhasil dalam rentang ini.")
  }
  cleanup()
  await open(one({}))
  expect(figure("Suhu")).toContain("Belum ada pembacaan dalam rentang ini.")
})

test("written data covers the whole range, and says what a day includes", async () => {
  // Read from 08.00 to 14.00 on each of the last 4 days.
  const daily = points(4 * 24 * 4, (i) => ({ bytes_written: i * 1e9 })).filter((p) => {
    const at = new Date(p.taken_at)
    return at.getHours() >= 8 && at.getHours() < 14
  })
  await open(one({}, { histories: { a: daily } }))
  const written = figure("Data tertulis per hari")
  expect(written).toContain("tidak diketahui")
  expect(written).toMatch(/Terbaru96 GB 24 Des, sejak 23 Des/)
  expect(written).toMatch(/Terendah96 GB 22 Des, sejak 21 DesTertinggi/)
  expect(written).toContain("Tulisan selama PC mati atau service berhenti dihitung pada hari pembacaan berikutnya.")
  const chart = drawn.find((d) => d.data[0].length === 8)! // 17 to 24 December
  expect(chart.data[1]).toEqual([null, null, null, null, 23e9, 96e9, 96e9, 96e9])
  expect(chart.options.scales!.x!.range).toEqual([new Date(2026, 11, 17).getTime() / 1000, new Date(2026, 11, 25).getTime() / 1000])
})

test("written data without a whole day has no lowest one, and without a gap no note about it", async () => {
  await open(one({}, { histories: { a: points(24 * 4, (i) => ({ bytes_written: i * 1e9 })) } }))
  const written = figure("Data tertulis per hari")
  expect(written).toContain("Terendahbelum ada hari yang lengkap")
  expect(written).not.toContain("Tulisan selama PC mati")
  cleanup()
  await open(one({}, { histories: { a: points(1, () => ({ bytes_written: 5 })) } }))
  expect(figure("Data tertulis per hari")).toContain("Jumlah per hari belum bisa dihitung")
})

test("a counter read once is not said to be unchanged", async () => {
  await open(one({}, { histories: { a: points(1, () => ({ crc_errors: 7 })) } }))
  expect(figure("Counter error")).toMatch(/Kesalahan CRC7 satu pembacaan, 24 Des, 14\.05/)
  expect(figure("Counter error")).not.toContain("tidak berubah")
})

test("a drive that is not read any more, or at an unknown time", async () => {
  const read = async (minutes: number) => {
    await open({ ...one({}), drives: [drive({ id: "a", last_read_at: at(minutes * minute) })] })
    const head = document.querySelector(".page-head")!.textContent
    cleanup()
    return head
  }
  expect(await read(46)).toContain("Tidak terbaca lagi")
  expect(await read(44)).not.toContain("Tidak terbaca lagi")
  expect(await read(-6)).toContain("Waktu tidak diketahui")
})

test("what is typed while saving stays", async () => {
  const fetch = await open(one({}))
  const usual = fetch.getMockImplementation()!
  let release = () => {}
  fetch.mockImplementation(async (path) => {
    if (path.endsWith("/rating")) await new Promise<void>((done) => (release = done))
    return usual(path)
  })
  await enter("300")
  fireEvent.change(field(), { target: { value: "3001" } })
  release()
  await pass(0)
  expect(field().value).toBe("3001")
  screen.getByText(/^Tersimpan: 300 TB/)
})

test("another range never shows the points of the one before", async () => {
  const sample = one({}, { histories: { a: points(6, () => ({ temperature_c: 33 })) } })
  const fetch = await open(sample)
  expect(screen.getByRole("button", { name: "7 hari" }).getAttribute("aria-pressed")).toBe("true")
  expect(figure("Suhu")).toContain("33 °C")
  const usual = fetch.getMockImplementation()!
  let release = () => {}
  fetch.mockImplementation(async (path) => {
    if (path.includes("range=30d")) await new Promise<void>((done) => (release = done))
    return usual(path)
  })
  await press("30 hari")
  screen.getByText("Memuat riwayat, rentang 30 hari.")
  expect(screen.queryByRole("heading", { level: 3 })).toBeNull()
  await press("24 jam")
  await pass(0)
  release() // the late answer for another range
  await pass(0)
  expect(drawn[0]!.options.scales!.x!.range).toEqual([Date.now() / 1000 - 24 * 3600, Date.now() / 1000])
})

test("charts are read again after 5 minutes, on demand, and each minute only after a failure", async () => {
  const fetch = await open(one({}, { histories: { a: points(6, () => ({ temperature_c: 33 })) } }))
  expect(historyCalls(fetch)).toHaveLength(1)
  await pass(4 * minute)
  expect(historyCalls(fetch)).toHaveLength(1)
  await pass(minute + 1000)
  expect(historyCalls(fetch)).toHaveLength(2)

  await press("Perbarui grafik")
  await pass(0)
  expect(historyCalls(fetch)).toHaveLength(3)
  screen.getByText(/Selesai diperbarui pukul 14\.10/)

  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => (path.includes("/history") ? new Response('{"error":"gangguan"}', { status: 500 }) : usual(path)))
  await press("Perbarui grafik")
  await pass(0)
  screen.getByText("1 riwayat gagal diperbarui.")
  screen.getByText(/^Data tidak bisa diperbarui \(gangguan\)/)
  expect(figure("Suhu")).toContain("Terbaru") // the old points stay, with the notice
  fetch.mockImplementation(usual)
  await pass(minute)
  expect(historyCalls(fetch)).toHaveLength(5)
  expect(screen.queryByText(/gangguan/)).toBeNull()
  expect(screen.queryByText(/gagal diperbarui/)).toBeNull()
})

test("a hidden tab does not read, and coming back reads only what is due", async () => {
  const fetch = await open(one({}, { histories: { a: points(6, () => ({})) } }))
  const hide = (hidden: boolean) =>
    act(async () => {
      Object.defineProperty(document, "hidden", { configurable: true, value: hidden })
      document.dispatchEvent(new Event("visibilitychange"))
    })
  try {
    await hide(true)
    await hide(false)
    await pass(0)
    expect(historyCalls(fetch)).toHaveLength(1)
    await hide(true)
    await pass(hour)
    expect(historyCalls(fetch)).toHaveLength(1)
    await hide(false)
    await pass(0)
    expect(historyCalls(fetch)).toHaveLength(2)
  } finally {
    Reflect.deleteProperty(document, "hidden")
  }
})
