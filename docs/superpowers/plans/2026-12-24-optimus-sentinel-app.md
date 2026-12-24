# Optimus Sentinel: Rencana 3 (Aplikasi, Dashboard, Installer)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Pengguna Windows memasang satu file `.exe`, lalu melihat kesehatan drive di jendela aplikasi dan menerima notifikasi desktop. Pengguna Linux mendapat dashboard yang sama di browser.

**Architecture:** `sentineld` menyajikan dashboard React yang di-embed, di port API yang sama. `sentinel` berjalan tanpa hak admin: satu proses tray mengambil notifikasi dari API, dan satu proses jendela WebView2 menampilkan dashboard. `sentinel` membuktikan bahwa ia memegang token tanpa pernah mengirim token itu, dan hanya mau bicara dengan server yang juga membuktikannya.

**Tech Stack:** Go, `golang.org/x/sys`, `github.com/jchv/go-webview2` (MIT, tanpa cgo), React 19, TypeScript, Vite, uPlot (MIT), Vitest, Playwright (Edge yang sudah terpasang), Inno Setup.

**Spec:** `docs/superpowers/specs/2026-12-24-optimus-sentinel-design.md`, arah visual di `DESIGN.md`.

**Dasar kode:** branch `feat/core` pada `6d05b86`.

## Keputusan yang perlu disetujui

| Keputusan | Alasan dan akibat |
|---|---|
| Sesi browser tidak lagi memakai cookie (menyimpang dari spec bagian 10). Kunci sesi dikirim lewat header `Authorization` dan disimpan di `sessionStorage` | Cookie ikut terkirim ke semua port di `127.0.0.1`. `sessionStorage` terikat pada port. Akibat: tab baru butuh `sentinel open` lagi, dan perlindungan dari skrip asing bergantung pada CSP |
| Tray ditulis sendiri dengan Win32, notifikasi lewat `Shell_NotifyIcon` | Tidak menambah pustaka tray, tidak perlu registrasi aplikasi toast. Tampilannya di Windows 11 harus diperiksa di Task 10 |
| Jendela dan tray adalah dua proses dari `sentinel.exe` yang sama | Menutup jendela tidak mematikan notifikasi, dan memori WebView2 dilepas |
| Alert `info` tidak memunculkan notifikasi desktop, hanya tampil di riwayat | Mencegah banjir notifikasi |
| Cadangan `config.json` dibatasi 5 terbaru, yang lebih lama dihapus program | Tiap cadangan memuat rahasia lama. Ini satu-satunya file yang dihapus otomatis |
| Installer berhenti bila smartmontools belum ada, dan menampilkan petunjuknya | Lisensi bundling belum dicek (spec: v1) |
| Port selain 47800 butuh opsi `--port` pada `sentinel` | Pengguna biasa tidak bisa membaca `config.json` |
| Inno Setup dipakai | Versi 7.1.1 menurut hasil pencarian, perlu dipastikan saat mengunduh. Pembuatnya [meminta pemakai komersial membeli lisensi](https://jrsoftware.org/isorder.php), meski tidak wajib secara hukum |
| Dial `DESIGN.md` (ENERGY 2, RHYTHM 2, MOTION 1) dan bagian "Usulan" di sana | Belum pernah disetujui, dan Task 4 sampai 6 bergantung padanya |

## Global Constraints

- Read-only terhadap drive. Argumen smartctl tetap `--scan --json` dan `--json -a -n standby <device>`.
- Tidak ada endpoint yang menjalankan perintah, menerima path device, atau menerima path file.
- API hanya bind `127.0.0.1`, port default `47800`. Tanpa autentikasi hanya file statis dashboard, `POST /api/session/hello`, dan `POST /api/session`.
- Token, kunci sesi, kode sesi, URL webhook, dan serial tidak pernah masuk log atau pesan error.
- Data tidak tersedia ditulis "tidak tersedia", tidak pernah 0 atau tanda kosong. Tidak ada teks yang menyatakan drive "aman", "sehat", atau "optimal".
- Teks status persis: "Tidak ada tanda masalah", "Perlu diperhatikan", "Risiko meningkat, pastikan backup", "Kritis, backup sekarang", "Tidak bisa dinilai".
- Dashboard tidak memuat apa pun dari internet: tanpa CDN, font luar, atau telemetri.
- Teks pengguna berbahasa Indonesia, tanpa karakter em dash. Angka dan waktu memakai locale `id-ID` dan zona waktu lokal.
- `CGO_ENABLED=0`. Build Windows dan Linux lolos, `GOOS=linux go vet ./...` bersih.
- `go build ./...` dan `go test ./...` harus lolos di checkout baru tanpa menjalankan npm.
- Tes tidak memasang service, tidak menulis registry, tidak menampilkan notifikasi, tidak membuka jendela, dan tidak menghubungi alamat di luar `127.0.0.1`.
- Versi npm dikunci lewat `package-lock.json`. Dependensi runtime web hanya `react`, `react-dom`, dan `uplot`.

## Review Focus

1. Port 47800 direbut program lain saat service mati: token tidak bocor, dan pengguna melihat bahwa pemantauan tidak terhubung. (Task 1, 7, 8)
2. Database diganti baru, sehingga ID notifikasi mulai lagi dari 1: notifikasi tetap muncul. (Task 2, 7)
3. Drive tanpa skor, tanpa suhu, standby, atau tidak ada drive sama sekali: layar tetap benar dan tidak menampilkan 0. (Task 4)
4. PC mati semalam: grafik terputus di celah itu, tidak ditarik garis lurus. (Task 5)
5. Installer dijalankan lagi saat service dan aplikasi terbuka, atau dijalankan oleh akun biasa dengan kata sandi admin lain: histori utuh, dan izin token jatuh ke pengguna yang sedang login. (Task 9)

## File Structure

| File | Tanggung jawab |
|---|---|
| `internal/session/session.go` | Rumus bukti yang dipakai server dan klien |
| `internal/client/client.go` | Klien API untuk `sentinel` |
| `internal/version/version.go` | `var Version = "dev"`, diisi lewat `-ldflags -X` |
| `internal/api/static.go` | Menyajikan dashboard dan header keamanannya |
| `web/embed.go`, `web/public/.gitkeep` | `//go:embed all:dist` |
| `web/src/` (`api.ts`, `session.ts`, `format.ts`, `theme.css`, `App.tsx`, `pages/`, `components/`) | Dashboard |
| `internal/devserver/main.go` | API dengan data contoh untuk pengembangan dan Playwright, tidak ikut dirilis |
| `internal/notify/` (`notify.go`, `show_linux.go`) | Memutuskan notifikasi mana yang tampil |
| `internal/tray/tray_windows.go` | Ikon, menu, dan balon Win32 |
| `internal/window/window_windows.go` | Jendela WebView2 |
| `cmd/sentinel/` (`main.go`, `run_windows.go`, `run_linux.go`) | Aplikasi pengguna |
| `packaging/windows/` (`setup.iss`, `build.ps1`), `packaging/linux/sentinel-notify.service` | Paket |

---

### Task 1: Sesi tanpa cookie dan klien yang memeriksa server

**Files:** Create `internal/session/session.go`, `internal/client/client.go`, tesnya. Modify `internal/api/auth.go`, `handlers.go`, `api_test.go`.

**Interfaces (Produces):**
```go
package session
const TokenFile = "api.token"                 // api memakai konstanta ini
type Role string
const ( Server Role = "sentinel-server"; Client Role = "sentinel-client" )
// base64url tanpa padding dari HMAC-SHA256(token, role\nport\nclientNonce\nserverNonce)
func Proof(token string, role Role, port int, clientNonce, serverNonce string) string

package client
var ErrNoToken, ErrUnreachable, ErrImpostor error
func New(port int, tokenPath string) *Client
func (c *Client) DashboardURL(ctx context.Context) (string, error)        // http://127.0.0.1:<port>/#code=<kode>
func (c *Client) Get(ctx context.Context, path string, out any) error     // membuat sesi sendiri, ulang sekali setelah 401
```

| Endpoint | Isi |
|---|---|
| `POST /api/session/hello` `{"nonce": c}` | `{"nonce": s, "proof": Proof(Server)}`. `c` harus base64url 32 byte, selain itu 400. `s` berlaku 60 detik, sekali pakai, paling banyak 64 yang disimpan (yang tertua dibuang) |
| `POST /api/session` `{"nonce": s, "proof": Proof(Client)}` atau `{"code": kode}` | `{"session": kunci, "expires_in_seconds": 43200}`, selain itu 401 |
| `POST /api/session/code` | Hanya untuk token atau sesi yang lahir dari bukti. Sesi yang lahir dari kode mendapat 403, supaya tidak bisa memperpanjang dirinya |

`Authorization: Bearer` menerima token atau kunci sesi. `GET /session`, cookie, dan aturan "cookie butuh Origin" dihapus. Pemeriksaan `Host` dan `Origin` tetap. Klien HTTP: tanpa proxy, tanpa mengikuti redirect, timeout 10 detik.

- [ ] Tulis tes API: bukti benar menghasilkan sesi yang bisa `GET /api/drives`; `s` dipakai dua kali 401; `s` setelah 61 detik 401; bukti dengan peran `Server` dikirim balik 401; kode dipakai dua kali 401; sesi dari kode meminta kode baru 403; sesi setelah 12 jam 401; permintaan yang hanya membawa cookie `sentinel_session` 401; `hello` ke-65 membuang yang pertama.
- [ ] Tulis tes klien dengan server palsu yang merekam semua byte masuk: server yang membalas bukti salah menghasilkan `ErrImpostor`, dan rekaman tidak memuat token maupun `Proof(Client)`; port tertutup menghasilkan `ErrUnreachable`; file token tidak terbaca menghasilkan `ErrNoToken`; sesi yang ditolak 401 diperbarui satu kali, bukan berulang.
- [ ] Jalankan `go test ./internal/api ./internal/client` (gagal), implementasikan, jalankan lagi (lolos).
- [ ] Perbarui bagian API di README: contoh `curl` memakai token langsung dan tidak memeriksa siapa yang menjawab di port itu.
- [ ] Commit `feat: prove token possession instead of sending it and drop the session cookie`.

### Task 2: Tambahan API dan pemangkasan cadangan

**Files:** Create `internal/version/version.go`. Modify `internal/api/handlers.go`, `dto.go`, `internal/store/outbox.go`, `internal/config/config.go`, `internal/client/client.go`, tesnya.

**Interfaces (Produces):**
```go
func (s *Store) LatestQueued(channel string) (int64, error)   // 0 bila kosong
type Notification struct { ID, AlertID int64; DeviceModel *string; Severity, State, Message string; CreatedAt time.Time } // client
func (c *Client) Notifications(ctx context.Context, after int64) (list []Notification, latest int64, err error)
```

- `GET /api/status`: `{"version": "...", "started_at": "..."}`.
- `GET /api/notifications` mendapat `"latest_id"`, dibaca sebelum daftar diambil.
- `config.Save` menyisakan 5 `config.json.bak-*` terbaru menurut nama, hanya setelah penyimpanan berhasil. Gagal menghapus cadangan tidak menggagalkan penyimpanan.

- [ ] Tulis tes: antrean kosong memberi `latest_id` 0; tiga baris dengan `after=99` memberi daftar kosong dan `latest_id` 3; baris kanal `webhook` tidak dihitung; tujuh kali `Save` menyisakan 5 cadangan dan yang tertua sudah hilang; file `config.json.bak-catatan.txt` tidak ikut dihapus (nama harus cocok pola waktu); `Save` yang gagal tidak menghapus apa pun.
- [ ] Gagal, implementasikan, lolos. Commit `feat: report status and latest notification, keep five config backups`.

### Task 3: Kerangka web, embed, dan sesi di halaman

**Files:** Create `web/` (`package.json`, `vite.config.ts`, `tsconfig.json`, `index.html`, `embed.go`, `public/.gitkeep`, `src/main.tsx`, `src/api.ts`, `src/session.ts`), `internal/api/static.go`, `internal/devserver/main.go`, tesnya. Modify `.gitignore`, `internal/api/handlers.go`.

**Interfaces (Produces):**
```ts
// session.ts
export async function start(): Promise<void>      // tukar #code=, lalu hapus fragment dengan history.replaceState
export async function renew(): Promise<boolean>   // lewat window.sentinelCode bila ada
declare global { interface Window { sentinelCode?: () => Promise<string> } }
// api.ts
export class ApiError extends Error { status: number }          // 0 = tidak terhubung
export async function call<T>(method: string, path: string, body?: unknown): Promise<T>  // 401: renew sekali, lalu ulang
export type Drive, DriveDetail, Point, Alert, Settings, Status   // cermin internal/api/dto.go, null tetap null
```

- `.gitignore`: tambah `node_modules/`, `!web/dist/`, `web/dist/*`, `!web/dist/.gitkeep`. Commit `web/dist/.gitkeep`; salinannya di `web/public` menjaga file itu tetap ada setelah `vite build`.
- Static: `/` dan `/assets/*` saja, hanya GET dan HEAD. Selain itu 404. Bila `index.html` tidak ada di embed, `/` menjawab 503 "Dashboard belum disertakan dalam build ini."
- CSP semua respons: `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'`.
- Halaman tanpa sesi menampilkan "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open." Tidak ada kolom untuk mengetik token.
- `internal/devserver`: store sementara berisi empat drive: tanpa masalah, kritis dengan alert terbuka, tanpa skor, dan standby lama; histori 30 hari dengan satu celah 9 jam. Mencetak URL dengan kode sesi. Opsi `--empty` untuk tanpa drive.

- [ ] Tes Go: `/` tanpa autentikasi 200 atau 503 dengan CSP di atas; `/assets/../../config.json` 404; `/api/drives` tanpa autentikasi tetap 401; `Host: evil.test` pada `/` 403.
- [ ] Tes Vitest: `start()` dengan `#code=abc` memanggil `POST /api/session` dan mengosongkan `location.hash`; dua `call` bersamaan yang mendapat 401 hanya memicu satu `renew`; jaringan putus menghasilkan `ApiError` status 0.
- [ ] Gagal, implementasikan, lolos. `npm --prefix web ci`, `npm --prefix web run build`, `go run ./internal/devserver`, buka URL-nya, konsol browser tanpa pelanggaran CSP.
- [ ] Pastikan `git clone` baru lolos `go test ./...` tanpa npm. Commit `feat: serve an embedded dashboard with fragment-based sessions`.

### Task 4: Tata letak dan halaman Ringkasan

Sebelum Task 4 sampai 6, muat skill `frontend-design:frontend-design`, `antislop:antislop`, `antislop-ui`, `antislop-human`, dan `antislop-copywriting`. Sebelum Task 5, muat juga `dataviz`.

**Files:** Create `web/src/theme.css`, `App.tsx`, `format.ts`, `components/` (`Sidebar`, `Gauge`, `DriveCard`, `StateView`), `pages/Overview.tsx`, tesnya, `web/e2e/overview.spec.ts`.

**Interfaces (Produces):**
```ts
export const NA = "tidak tersedia"
export function temperature(v: number | null): string     // "37 °C" | NA
export function bytes(v: number | null): string           // desimal: "85,3 TB"
export function count(v: number | null): string
export function ago(iso: string | null, now: Date): string // "5 menit lalu" | "belum pernah"
export function statusText(s: Drive["status"]): string
export function lowest(drives: Drive[]): Drive | null      // skor terendah; null hanya bila tidak ada yang punya skor
export function usePoll<T>(path: string, everyMs: number): { data: T | null; error: ApiError | null; reload(): void }
```

Isi layar, menurut `DESIGN.md`:

- Navigasi: Ringkasan, Suhu, Riwayat alert, Pengaturan. Rute memakai hash (`#/`, `#/drive/<id>`, `#/temperature`, `#/alerts`, `#/settings`).
- Gauge: skor drive terendah, nama drive, keyakinan. Bila ada drive lain tanpa skor, tampil "N drive tidak bisa dinilai" di bawahnya.
- Pil status: jumlah alert aktif (`open` dan `acknowledged`), atau "Tidak ada alert aktif".
- Lencana sidebar: "Terakhir dibaca 5 menit lalu", dan peringatan bila lebih lama dari tiga kali interval.
- Kartu drive: model, jenis, skor, status, suhu, terakhir dibaca, tanda "data usang" bila `stale`.
- Bawah: ringkasan suhu, data tertulis, dan counter error. Tidak ada peta sektor, IOPS, benchmark, atau kipas.
- Poll 60 detik, berhenti saat tab tersembunyi. Data lama tetap tampil saat poll gagal, dengan keterangan "Tidak terhubung ke service, data terakhir dari <waktu>".

- [ ] Tes Vitest: `temperature(null)` adalah `NA` dan `temperature(0)` adalah `"0 °C"`; `lowest` mengabaikan skor null; keempat keadaan (memuat, kosong, error, isi); keadaan kosong berbunyi "Belum ada drive yang terbaca."; tidak ada teks "aman", "sehat", atau "optimal" di hasil render.
- [ ] Tes kontras: semua pasangan teks dan latar di `theme.css` minimal 4.5:1, gauge dan ikon status minimal 3:1. Status tidak hanya dibedakan lewat warna.
- [ ] Tes Playwright (`channel: "msedge"`) terhadap devserver, lebar 1280 dan 480: tidak ada scroll mendatar, semua navigasi bisa dicapai dengan Tab dan fokusnya terlihat, `prefers-reduced-motion` dipatuhi, axe tanpa pelanggaran serius.
- [ ] Gagal, implementasikan, lolos. Periksa tangkapan layar terhadap `DESIGN.md`. Commit `feat: dashboard overview`.

### Task 5: Detail drive, grafik, dan Suhu

**Files:** Create `web/src/pages/Drive.tsx`, `pages/Temperature.tsx`, `components/Chart.tsx`, `series.ts`, tesnya, `web/e2e/drive.spec.ts`.

**Interfaces (Produces):**
```ts
export type Range = "24h" | "7d" | "30d" | "all"
export function toSeries(points: Point[], pick: (p: Point) => number | null): [number[], (number | null)[]]
export function writtenPerDay(points: Point[]): { day: string; bytes: number | null }[]
```

`toSeries` menyisipkan `null` di antara dua titik bila jaraknya lebih dari `max(1 jam, 3 x median jarak)`, dan titik dengan status selain `ok` bernilai `null`. `writtenPerDay` memakai selisih counter; counter yang turun menghasilkan `null` untuk hari itu.

- Detail: skor, alasan beserta penalti atau batasnya, keyakinan, perkiraan keausan (rentang hari, "lebih dari 5 tahun", atau "belum bisa diperkirakan" dengan sebabnya; HDD: "tidak ada perkiraan untuk HDD"), semua metrik, serial.
- Rating TBW: input dalam TB desimal, dikirim sebagai byte, kosong berarti `null`. Pesan error server ditampilkan di samping input.
- Grafik: suhu, data tertulis per hari, `percentage_used`, counter error. Metrik yang seluruhnya `null` ditulis "tidak dilaporkan drive ini", bukan grafik kosong.
- Suhu: satu grafik per drive dengan garis ambang dari drive bila dilaporkan. Tidak ada kontrol kipas.
- Setiap grafik punya ringkasan teks: nilai terbaru, terendah, tertinggi.

- [ ] Tes Vitest: celah 9 jam dalam data per 15 menit menghasilkan tepat satu `null`; sampel 6 jam yang merata tidak menghasilkan `null`; pembacaan gagal tidak menjadi 0; `writtenPerDay` dengan counter turun memberi `null`, bukan angka negatif; input "300" mengirim `300000000000000`; input "0" dan "abc" ditolak sebelum dikirim.
- [ ] Tes Playwright: garis suhu terputus pada celah data contoh; ID drive yang tidak ada menampilkan "Drive tidak ditemukan" dengan tautan ke Ringkasan.
- [ ] Gagal, implementasikan, lolos. Commit `feat: drive details, history charts and temperature page`.

### Task 6: Riwayat alert dan Pengaturan

**Files:** Create `web/src/pages/Alerts.tsx`, `pages/Settings.tsx`, tesnya, `web/e2e/settings.spec.ts`.

- Alert: filter severity dan status dikirim ke API, nama drive dari `/api/drives`, tombol "Tandai sudah dilihat" hanya pada alert `open`. Jawaban 409 memuat ulang daftar.
- Keadaan kosong tanpa filter: "Belum ada alert." Dengan filter: "Tidak ada alert yang cocok dengan filter."
- Pengaturan: interval 1 sampai 1440 menit; webhook dengan URL dan rahasia (16 sampai 512 byte), keduanya wajib bersama; tombol matikan webhook; `webhook.error` ditampilkan. URL yang tersimpan tidak bisa ditampilkan, dan halaman mengatakannya.
- Sebelum menyimpan webhook: "Isi alert serta ID, model, dan nomor seri drive akan dikirim ke alamat ini."
- Versi program dari `/api/status` di bagian bawah.

- [ ] Tes Vitest: acknowledge gagal mengembalikan tombol dan menampilkan pesan; rahasia 15 byte ditolak sebelum dikirim, termasuk karakter multibyte yang dihitung per byte; setelah tersimpan, kolom rahasia dikosongkan; interval 0 dan 1441 ditolak.
- [ ] Tes Playwright: simpan webhook, muat ulang, URL dan rahasia tidak ada di DOM maupun `sessionStorage`.
- [ ] Gagal, implementasikan, lolos. Commit `feat: alert history and settings pages`.

**Titik henti:** dashboard lengkap dan bisa dicoba lewat devserver. Minta pengguna melihatnya sebelum Task 7.

### Task 7: Logika notifikasi dan perintah Linux

**Files:** Create `internal/notify/notify.go`, `show_linux.go`, tesnya, `cmd/sentinel/main.go`, `run_linux.go`, `packaging/linux/sentinel-notify.service`. Modify `README.md`.

**Interfaces (Produces):**
```go
type Source interface { Notifications(ctx context.Context, after int64) ([]client.Notification, int64, error) }
type Message struct { Title, Body string; Critical bool }
type Poller struct { Source Source; Show func(Message) error; StatePath string; Now func() time.Time }
func (p *Poller) Step(ctx context.Context) error                 // satu putaran
func (p *Poller) Run(ctx context.Context, every time.Duration)   // 30 detik
func (p *Poller) Connected() bool
```

| Aturan | Nilai |
|---|---|
| File keadaan | `{"last_id": n}` di `%LOCALAPPDATA%\OptimusSentinel\notify.json` atau `$XDG_STATE_HOME/optimus-sentinel/notify.json` |
| `latest < last_id` | `last_id` kembali ke 0, lalu daftar diambil lagi |
| Dilewati tanpa ditampilkan | severity `info`, atau `created_at` lebih dari 7 hari |
| Lebih dari 3 sekaligus | satu pesan: "N alert baru, M di antaranya kritis" |
| Judul | "Kritis: <model>" atau "Peringatan: <model>", "Drive tanpa nama" bila model null |
| Disimpan | setelah `Show` berhasil; bila `Show` gagal, dicoba lagi pada putaran berikutnya |
| Putus lebih dari 5 menit | satu kali "Pemantauan drive tidak terhubung", diulang hanya setelah sempat tersambung |

CLI: `sentinel open` dan `sentinel notify` (Linux), opsi `--port <n>` dan `--data <folder>`. `open` memanggil `xdg-open`, `notify` memanggil `notify-send` dengan argumen terpisah, tanpa shell, dan `--` sebelum teks. Unit pengguna: `ExecStart=/usr/local/bin/sentinel notify`, `Restart=on-failure`, `RestartSec=60`.

- [ ] Tes dengan jam palsu: tiap baris tabel di atas; file keadaan rusak dianggap 0 dan diganti; `ErrImpostor` dihitung sebagai putus; pesan yang diawali `-` tidak menjadi opsi `notify-send`; restart tidak mengulang notifikasi yang sudah tampil.
- [ ] Gagal, implementasikan, lolos, `GOOS=linux go vet ./...`. README menandai Linux belum pernah dijalankan. Commit `feat: desktop notification poller and Linux commands`.

### Task 8: Aplikasi Windows

**Files:** Create `internal/tray/tray_windows.go`, `internal/window/window_windows.go`, tesnya, `cmd/sentinel/run_windows.go`, `cmd/sentinel/winres/` (ikon perisai, manifest `PerMonitorV2` dan `asInvoker`), file `.syso` hasil `go run github.com/tc-hib/go-winres@v0.3.3`. Modify `go.mod`.

**Interfaces (Produces):**
```go
package tray
type Tray struct { Tooltip string; OnOpen, OnQuit func() }
func (t *Tray) Run(ctx context.Context) error       // mengunci thread OS, kembali saat ctx selesai
func (t *Tray) Notify(m notify.Message) error       // aman dari goroutine lain
func (t *Tray) SetTooltip(s string)

package window
type Options struct { Title, DataPath string; URL func(ctx context.Context) (string, error) }
func Run(o Options) error                           // kembali saat jendela ditutup
```

- `sentinel.exe` tanpa argumen: mulai `sentinel.exe tray` bila belum ada, lalu buka jendela. Bila jendela sudah terbuka, tampilkan yang itu dan keluar.
- `sentinel.exe tray`: satu per sesi pengguna, lewat mutex `Local\OptimusSentinelTray`. Bila token tidak bisa dibaca, keluar dengan kode 0 tanpa pesan, karena shortcut Startup berlaku untuk semua akun.
- Klik ikon atau notifikasi membuka jendela. Menu: "Buka Optimus Sentinel", "Keluar". Tooltip: "Optimus Sentinel" atau "Optimus Sentinel: tidak terhubung".
- Ikon dipasang lagi saat menerima pesan `TaskbarCreated`.
- `DataPath` WebView2: `%LOCALAPPDATA%\OptimusSentinel\webview`. `window.sentinelCode` di-bind ke fungsi tanpa argumen yang mengembalikan kode baru lewat `client`, jadi server palsu tidak mendapat apa pun.
- Service tidak terhubung: jendela menampilkan halaman lokal "Service pemantau tidak menjawab" dengan tombol "Coba lagi" dan perintah `sc.exe query OptimusSentinel`. `ErrNoToken`: "Akun ini tidak punya izin membuka data pemantauan."
- WebView2 Runtime tidak ada: `MessageBox` dengan petunjuk memasangnya, tidak keluar diam-diam.

- [ ] Tes: teks balon dipotong di batas `NOTIFYICONDATAW` (judul 63, isi 255 unit UTF-16) tanpa memecah surrogate pair; ukuran struct cocok dengan 976 byte pada amd64; pemetaan error klien ke halaman lokal; halaman lokal meng-escape teks; panggilan `Notify` sebelum ikon siap mengembalikan error. Pemanggilan Win32 dibungkus variabel yang diganti tes.
- [ ] Gagal, implementasikan, lolos. `go build -ldflags "-H windowsgui" -o dist/sentinel.exe ./cmd/sentinel`.
- [ ] Uji manual dengan service yang berjalan: jendela terbuka, Tab berpindah di dalam halaman, skala 100% dan 150% tajam, `taskkill /f /im explorer.exe` lalu jalankan lagi dan ikon kembali. Matikan `explorer.exe` hanya setelah pengguna setuju.
- [ ] Commit `feat: Windows window and tray`.

### Task 9: Installer

**Files:** Create `packaging/windows/setup.iss`, `build.ps1`. Modify `internal/service/install.go`, `install_windows.go`, `cmd/sentineld/main.go`, `internal/platform/`, tesnya, `README.md`.

**Interfaces (Produces):**
```go
func SessionUser() (string, error)   // platform: DOMAIN\nama pemilik sesi desktop ini, lewat WTSQuerySessionInformationW
```
CLI: `sentineld install --session-user` sebagai pengganti `--user`, tidak boleh keduanya. Ini memberi izin token kepada pengguna yang login, juga bila UAC memakai akun admin lain.

`build.ps1 -Version 0.1.0`: `npm ci`, tes web, build web, `go vet`, `go test ./...`, dua build dengan `-trimpath` dan versi, lalu `iscc`. Berhenti pada kegagalan pertama. Hasil: `dist\OptimusSentinel-Setup-<versi>.exe`.

`setup.iss`:

| Tahap | Perilaku |
|---|---|
| Awal | 64-bit, `PrivilegesRequired=admin`, `{autopf}\OptimusSentinel` tanpa pilihan folder. Berhenti bila `C:\Program Files\smartmontools\bin\smartctl.exe` tidak ada, dengan petunjuk |
| Folder data ada, service tidak | Tanya "Pakai data lama di <folder>?", bawaan Tidak, dan Tidak membatalkan pemasangan |
| Upgrade | Tutup `sentinel.exe`, jalankan `sentineld uninstall` lama, ganti file, `install --session-user --use-existing-data` |
| Gagal memasang service | Tampilkan pesan dari `sentineld`, jangan melaporkan sukses |
| Shortcut | Start Menu ke `sentinel.exe`, Startup semua pengguna ke `sentinel.exe tray` |
| Selesai | Buka aplikasi sebagai pengguna asal (`runasoriginaluser`) |
| Uninstall | Tutup aplikasi, `sentineld uninstall`, lalu tanya "Hapus juga histori dan pengaturan?", bawaan Tidak. Mode senyap tidak menghapus data |

- [ ] Tes Go: `--user` bersama `--session-user` ditolak dengan kode 2; `SessionUser` yang gagal menghentikan pemasangan sebelum `Create`; akun yang tampil di keluaran adalah hasil `SessionUser`.
- [ ] Minta izin memasang Inno Setup. `winget` tidak tersedia di mesin ini, jadi unduh dari jrsoftware.org dan periksa tanda tangan digitalnya.
- [ ] `build.ps1` menghasilkan installer. Commit `feat: Windows installer`.

### Task 10: Uji di mesin nyata (tiap bagian butuh izin pengguna)

- [ ] Upgrade di atas service yang sekarang terpasang: histori sejak 2026-12-24 utuh, ACL token milik pengguna yang login, aplikasi terbuka sendiri.
- [ ] Install, uninstall dengan data disimpan, install lagi, lalu uninstall dengan data dihapus. Yang terakhir dijalankan hanya setelah folder data disalin.
- [ ] Alert ujung ke ujung tanpa menyentuh service asli: `sentineld run --data "C:\Program Files\OptimusSentinel-uji\data"` pada port 47801 dengan smartctl palsu dari `testdata/smartctl/synthetic-nvme.json` yang diberi `critical_warning`, penerima webhook di `127.0.0.1`, dan `sentinel.exe tray --port 47801 --data <folder uji>`. Periksa tanda tangan HMAC, percobaan ulang setelah penerima dimatikan, serta tampilan notifikasi biasa dan saat Jangan Ganggu aktif. Hapus folder uji sesudahnya.
- [ ] `taskkill /F` pada proses service: service hidup lagi setelah sekitar 60 detik. `config.json` dirusak sementara (salinannya disimpan): alasan gagal muncul di Event Viewer.
- [ ] Nilai di layar cocok dengan `smartctl -a` untuk kedua NVMe.
- [ ] Restart Windows: tray muncul dan notifikasi lama tidak terulang.
- [ ] Mulai uji 7 hari dengan versi yang dipasang installer. Lulus bila PID tidak berubah tanpa sebab, celah histori hanya saat PC mati atau tidur, dan tidak ada dua alert terbuka dengan `(device_id, rule_id)` yang sama. Catat tanggal mulai dan selesai.
- [ ] Perbarui README dan status pengujian. Commit `docs: record app and installer test results`.

**Syarat MVP yang tidak bisa dipenuhi di mesin ini:** spec meminta satu drive SATA nyata, sedangkan yang terpasang hanya dua NVMe (satu lewat USB). Linux di mesin fisik juga belum tersedia. Keduanya tetap tertulis belum diuji di README.

---

## Ditunda

Email, retensi data, `.deb`, bundling smartctl, code signing (SmartScreen akan memperingatkan pengguna), ekspor laporan, IOPS, kapasitas terpakai, dan mode terang.
