# Optimus Sentinel: Rencana 2 (Service dan API)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `sentineld` berjalan terus sebagai service Windows atau systemd, mengumpulkan data berkala, mengirim webhook lewat antrean yang tahan restart, dan melayani API lokal untuk UI.

**Architecture:** Satu proses: penjadwal memanggil `app.RunOnce`, alert yang disimpan masuk tabel antrean dalam transaksi yang sama, pengirim terpisah menguras antrean, dan API HTTP di 127.0.0.1 membaca store yang sama. Konfigurasi, token, dan database ada di satu folder data yang hanya bisa diubah admin.

**Tech Stack:** Go (stdlib `net/http`), `golang.org/x/sys` (sudah ada di modul, kini dipakai langsung: service Windows, DPAPI, ACL), SQLite. Tidak ada modul baru.

**Spec:** `docs/superpowers/specs/2026-12-24-optimus-sentinel-design.md`

**Dasar kode:** branch `feat/core` pada `5643d5a`.

## Pembagian

| Rencana | Isi |
|---|---|
| 2 (ini) | Service, antrean webhook, API, pengamanan folder dan rahasia, instalasi service |
| 3 | Aplikasi jendela dan tray, notifikasi desktop, dashboard, grafik, installer `.exe`, `sentinel open` dan `sentinel notify`, uji 7 hari |

Email tidak ada di keduanya: spec bagian 13 menempatkannya di v1. Rencana 3 butuh arah visual dari pengguna sebelum ditulis.

## Keputusan yang perlu disetujui

| Keputusan | Alasan |
|---|---|
| Rahasia Linux tidak dienkripsi, hanya file 0600 milik root | Sesuai spec; kunci enkripsi di mesin yang sama tidak menambah perlindungan |
| URL webhook diperlakukan sebagai rahasia | URL bisa memuat token |
| Log service dirotasi pada 5 MB, satu cadangan `sentineld.log.1` yang ditimpa | Log milik program sendiri; tanpa batas, disk penuh |
| Antrean berhenti mencoba setelah 7 hari dan mencatat gagal | Alert basi tidak berguna |
| Token API terbaca oleh pengguna yang memasang | Spec bagian 9; siapa pun yang berjalan sebagai pengguna itu bisa membaca data drive dan mengubah pengaturan webhook |
| Installer Linux berupa file unit dan langkah README, tanpa perintah `install` | Paket `.deb` ada di v1 |

## Global Constraints

- Read-only terhadap drive. Argumen smartctl tetap `--scan --json` dan `--json -a -n standby <device>`.
- Tidak ada endpoint yang menjalankan perintah, menerima path device, atau menerima path file.
- Rahasia tidak pernah dikembalikan lewat API, ditulis ke log, atau masuk pesan error.
- API hanya bind `127.0.0.1`, port default `47800`. Setiap permintaan butuh token atau cookie sesi.
- Interval default 15 menit, rentang 1 sampai 1440.
- Data tidak tersedia bernilai `null` di JSON, tidak pernah 0. Tidak ada teks yang menyatakan drive "aman".
- File yang sudah ada tidak ditimpa tanpa cadangan. Tidak ada baris database yang dihapus.
- Data tidak keluar mesin kecuali webhook yang diisi pengguna.
- `CGO_ENABLED=0`; build Windows dan Linux harus lolos; `GOOS=linux go vet ./...` bersih.
- Pesan untuk pengguna berbahasa Indonesia, tanpa karakter em dash.
- Tes tidak boleh memasang service, mengubah ACL di luar folder tes, menjalankan smartctl asli, atau membuka koneksi ke luar 127.0.0.1.

## Review Focus

1. PC sleep atau jam mundur beberapa jam: penjadwal tidak menumpuk siklus, antrean tidak macet sampai waktu lama itu terlewati. (Task 5, 7)
2. Database `once` lama dibuka oleh service: migrasi berjalan, histori utuh, cadangan dibuat. (Task 3)
3. Folder data sudah ada dan dibuat pengguna biasa: service menolak jalan dengan pesan jelas, tanpa mengubah folder. (Task 1)
4. Halaman web jahat di browser memanggil `127.0.0.1:47800` (termasuk DNS rebinding): ditolak. (Task 6)
5. `config.json` rusak atau setengah tertulis: service tidak menimpanya dengan default. (Task 2)

## File Structure

| File | Tanggung jawab |
|---|---|
| `internal/platform/` (`perm.go`, `perm_windows.go`, `perm_linux.go`, `seal_*.go`) | Folder data, pemeriksaan izin, penyegelan rahasia |
| `internal/config/config.go` | Baca dan tulis `config.json` |
| `internal/store/migrations/0002_outbox.sql`, `0003_prefail.sql`, `outbox.go`, `queries.go` | Antrean dan query untuk API |
| `internal/dispatch/dispatch.go` | Menguras antrean webhook |
| `internal/api/` (`auth.go`, `handlers.go`, `dto.go`) | HTTP lokal |
| `internal/service/` (`run.go`, `log.go`, `scm_windows.go`, `scm_linux.go`) | Siklus hidup service |
| `cmd/sentineld/main.go` | Subperintah `run`, `install`, `uninstall`, `once` |
| `packaging/linux/sentineld.service` | Unit systemd |

---

### Task 1: Folder data dan pemeriksaan izin

**Files:** Create `internal/platform/perm.go`, `perm_windows.go`, `perm_linux.go`, `perm_windows_test.go`, `perm_linux_test.go`.

**Interfaces (Produces):**
```go
func DefaultDataDir() string      // %ProgramData%\OptimusSentinel | /var/lib/optimus-sentinel
func DefaultSmartctl() string     // %ProgramFiles%\smartmontools\bin\smartctl.exe | /usr/sbin/smartctl
func SecureDataDir(path string) error       // buat bila belum ada; bila ada, hanya periksa
func CheckAdminOnly(path string) error      // file beserta foldernya tidak bisa ditulis non-admin
var ErrInsecure error                       // dibungkus oleh dua fungsi di atas
```

Windows: SDDL folder baru `O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)`, dipasang saat folder dibuat. Penulis yang diizinkan: SYSTEM, Administrators, TrustedInstaller; ACE inherit-only untuk CREATOR OWNER diabaikan; pemilik harus salah satu dari ketiganya. Keputusan izin ada di fungsi murni `checkDescriptor(sd *windows.SECURITY_DESCRIPTOR) error` agar bisa diuji tanpa elevasi.
Linux: folder baru 0750 milik root, grup `sentinel` bila ada; ditolak bila pemilik bukan root atau grup/lainnya bisa menulis.

- [ ] Tes Windows gagal dulu:
```go
ok  := "O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"           // nil
ro  := "O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)"    // nil (Users baca saja)
bad := []string{
  "O:BAD:(A;;FA;;;SY)(A;;FA;;;BU)",      // Users menulis
  "O:BAD:(A;;FA;;;SY)(A;;0x2;;;WD)",     // Everyone menulis data
  "O:BUD:(A;;FA;;;SY)",                  // pemilik Users
  "O:BA",                                // tanpa DACL
}
// untuk setiap bad: errors.Is(err, ErrInsecure)
```
  Tambah: `SecureDataDir` pada `t.TempDir()` mengembalikan `ErrInsecure` (folder milik pengguna) dan isi serta ACL folder tidak berubah.
- [ ] Tes Linux (tabel mode dan uid lewat fungsi murni `checkMode(uid uint32, mode fs.FileMode) error`): `(0,0750)` nil; `(0,0775)`, `(0,0757)`, `(1000,0750)` `ErrInsecure`.
- [ ] Jalankan `go test ./internal/platform` (gagal), implementasikan, jalankan lagi (lolos). `GOOS=linux go vet ./internal/platform`. Tes Linux hanya terkompilasi (`GOOS=linux go test -c`), catat belum dijalankan.
- [ ] Commit `feat: secure data directory and admin-only path checks`.

### Task 2: Konfigurasi dan rahasia

**Files:** Create `internal/platform/seal_windows.go` (DPAPI `CryptProtectData`), `seal_linux.go` (apa adanya), `internal/config/config.go`, `config_test.go`.

**Interfaces (Produces):**
```go
func Seal(plain []byte) ([]byte, error)   // platform
func Unseal(sealed []byte) ([]byte, error)

type Config struct {
  IntervalMinutes int    `json:"interval_minutes"`
  Port            int    `json:"port"`
  Smartctl        string `json:"smartctl"`
  WebhookURL      []byte `json:"webhook_url,omitempty"`    // tersegel
  WebhookSecret   []byte `json:"webhook_secret,omitempty"` // tersegel
}
func Load(dir string) (Config, error)  // file tidak ada: default, nil
func Save(dir string, c Config) error  // cadangan, tulis file sementara, rename
func (c Config) Validate() error
```

- [ ] Tes: default `{15, 47800, platform.DefaultSmartctl()}`; `Load` file berisi `{"port":` mengembalikan error dan file tidak berubah; `Validate` menolak interval 0 dan 1441, port 0 dan 70000, smartctl relatif; `Save` kedua membuat `config.json.bak-<UTC>` berisi versi pertama; `Unseal(Seal(x)) == x`; di Windows, byte file tidak memuat teks rahasia.
- [ ] Gagal, implementasikan, lolos. Commit `feat: service configuration with sealed secrets`.

### Task 3: Antrean pengiriman di store

**Files:** Create `migrations/0002_outbox.sql`, `outbox.go`, `outbox_test.go`.

Tabel `outbox(id INTEGER PRIMARY KEY AUTOINCREMENT, alert_id, device_id, channel, rule_id, severity, state, message, opened_at, created_at, due_at, attempts, done_at NULL, ok NULL)`, indeks `(channel, done_at, due_at)`. Isi alert disalin, sehingga pesan yang dikirim adalah yang berlaku saat diantrekan.

**Interfaces (Produces):**
```go
type Queued struct { ID int64; Alert alert.Alert; DeviceID string; Attempts int; CreatedAt, DueAt time.Time }
func (s *Store) SaveAlertAndQueue(a *alert.Alert, channels []string, now time.Time) error // satu transaksi
func (s *Store) Due(channel string, now time.Time, limit int) ([]Queued, error)          // severity turun, lalu id
func (s *Store) Reschedule(id int64, attempts int, due time.Time) error
func (s *Store) Finish(id int64, attempts int, ok bool, at time.Time) error
func (s *Store) After(channel string, id int64, limit int) ([]Queued, error)             // untuk notifikasi desktop
func (s *Store) Device(id string) (model.Device, bool, error)
```

- [ ] Tes: database skema 1 berisi device, snapshot, dan alert dibuka menjadi skema 2 dengan baris utuh dan satu file `.bak-v1-*`; `SaveAlertAndQueue` yang gagal pada insert antrean (channel `""` ditolak `CHECK`) tidak menyimpan alert; critical keluar sebelum warning; `due_at` di masa depan tidak keluar; setelah `Finish` tidak keluar lagi; antrean bertahan setelah `Close` dan `Open`.
- [ ] Gagal, implementasikan, lolos. Commit `feat: persistent alert outbox`.

### Task 4: Atribut prefail yang gagal disimpan

Menutup celah yang tercatat di README: alert `ata_prefail` selesai padahal hanya barisnya yang hilang.

**Files:** Modify `internal/model/model.go`, `internal/normalize/ata.go`, `internal/scoring/scoring.go`, `internal/store/store.go`, `README.md`. Create `migrations/0003_prefail.sql` (kolom teks `prefail_ids`, `prefail_failing_ids` di `snapshots`).

**Interfaces (Produces):** `Metrics.PrefailIDs, PrefailFailingIDs []int` (ID baris prefail yang ada, dan yang `when_failed` "now").

Aturan: `Clear["ata_prefail"]` benar hanya bila setiap ID yang pernah gagal (sejak sampel bersih terakhir) ada di `PrefailIDs` sampel terbaru dan tidak ada di `PrefailFailingIDs`. ID dibaca dari flag baris, walau `raw` tidak bisa diurai. Selama belum `Clear`, penalti dan batas skor 20 tetap berlaku.

- [ ] Tes: sampel 1 gagal di ID 5 (baris prefail 1 dan 5 ada); sampel 2 sampai 5 hanya baris 1: skor tetap ≤ 20 dan alert tetap terbuka. Sampel dengan baris 5 sehat tiga kali: resolved. Snapshot lama tanpa kolom baru: perilaku seperti sekarang.
- [ ] Gagal, implementasikan, lolos, perbarui batasan di README. Commit `fix: keep a failing prefail attribute until it is seen healthy`.

### Task 5: Pipeline memakai antrean, dan pengirim

**Files:** Modify `internal/app/once.go`, `internal/alert/alert.go`, `internal/alert/webhook.go`. Create `internal/dispatch/dispatch.go`, `dispatch_test.go`.

**Interfaces:**
```go
// app.App
Channels []string // kosong: perilaku `once` sekarang. Isi: alert tersimpan diantrekan, bukan dikirim.
// alert
func Remind(active []Alert, now time.Time) (due []Alert) // critical "open" yang LastNotifiedAt-nya ≥ 24 jam
// Webhook
SingleAttempt bool
var ErrPermanent error // membungkus kegagalan yang tidak layak diulang
// dispatch
type Dispatcher struct { Store *store.Store; Sender func() (app.Notifier, error); Now func() time.Time }
func (d *Dispatcher) Once(ctx context.Context) error // kirim semua yang jatuh tempo, satu percobaan per baris
```

Jadwal ulang: 1 menit, 5 menit, 15 menit, 1 jam, lalu tiap 6 jam; menyerah saat umur baris melewati 7 hari. `due_at` yang lebih dari 6 jam di depan `Now` (jam mundur) dianggap jatuh tempo. Alert critical yang tidak bisa disimpan tetap dikirim langsung, di goroutine dengan batas waktu 10 detik. `RunOnce` memanggil `Remind` untuk drive standby (catatan M5 pada review akhir).

- [ ] Tes: dengan `Channels`, `RunOnce` tidak memanggil `Notifier` dan `Due("webhook")` berisi alert; drive standby 25 jam dengan `smart_failed` terbuka mengantrekan satu pengingat, tidak dua pada siklus berikutnya; `Once` gagal dua kali menghasilkan `due_at` +1 lalu +5 menit; `ErrPermanent` (HTTP 400, atau tanpa URL) langsung `Finish(ok=false)` kecuali URL belum diisi, yang membiarkan antrean; baris umur 8 hari yang gagal selesai; restart di tengah tidak menghilangkan baris; tes `once` yang ada tetap lolos tanpa diubah.
- [ ] Gagal, implementasikan, lolos. Commit `feat: queue alerts and deliver them with persisted retries`.

### Task 6: API lokal

**Files:** Create `internal/api/auth.go`, `dto.go`, `handlers.go`, tesnya, dan `internal/store/queries.go`.

**Interfaces (Produces):**
```go
type Deps struct { Store *store.Store; Token string; Port int; DataDir string; ConfigChanged func(); Now func() time.Time }
func New(d Deps) http.Handler
func EnsureToken(dir string) (string, error) // 32 byte acak, base64url; file `api.token`; tidak pernah ditimpa
```

| Metode dan path | Isi |
|---|---|
| `GET /api/drives` | id, model, jenis, status, skor, keyakinan, suhu, terakhir dibaca |
| `GET /api/drives/{id}` | device (serial termasuk), penilaian terakhir dengan alasan dan keausan, metrik terakhir |
| `GET /api/drives/{id}/history?range=24h\|7d\|30d\|all` | suhu, byte ditulis, percentage_used, counter error; paling banyak 2000 titik (sampel terakhir per ember waktu) |
| `PUT /api/drives/{id}/rating` | `{"rating_tbw_bytes": n \| null}` |
| `GET /api/alerts?state=&severity=&limit=` | terbaru dulu, limit default 100, maksimum 500 |
| `POST /api/alerts/{id}/ack` | open menjadi acknowledged; selain itu 409 |
| `GET /api/notifications?after=` | antrean kanal `desktop` |
| `GET /api/settings`, `PUT /api/settings` | interval; webhook hanya `"configured": true/false`; PUT menerima URL dan rahasia baru |
| `POST /api/session/code`, `GET /session?code=` | kode sekali pakai 60 detik menjadi cookie `HttpOnly; SameSite=Strict` |

Aturan auth: `Host` harus `127.0.0.1:<port>` atau `localhost:<port>`; `Origin` bila ada harus cocok; permintaan yang mengubah data dengan cookie wajib punya `Origin`; token lewat `Authorization: Bearer`, dibandingkan konstan waktu; tanpa header CORS; body maksimum 64 KiB; field JSON tak dikenal ditolak.

- [ ] Tes: tanpa token 401; token salah 401; `Host: evil.test` 403; `Origin: http://evil.test` 403; PUT dengan cookie tanpa `Origin` 403; kode sesi dipakai dua kali 401, lewat 60 detik 401; `GET /api/settings` tidak memuat URL atau rahasia; metrik `nil` keluar sebagai `null`; id tak ada 404; `range=abc` 400; rating negatif 400; 5000 snapshot menghasilkan ≤ 2000 titik; `EnsureToken` kedua mengembalikan token yang sama.
- [ ] Gagal, implementasikan, lolos. Commit `feat: local HTTP API with token and session auth`.

### Task 7: Siklus service

**Files:** Create `internal/service/run.go`, `log.go`, tesnya. Modify `cmd/sentineld/main.go`.

**Interfaces:**
```go
type Options struct { DataDir string; Collector func(smartctl string) (collector.Collector, error); Listen func(addr string) (net.Listener, error); Log io.Writer }
func Run(ctx context.Context, o Options) error
```
CLI: `sentineld run [--data <folder>]`.

Urutan: `SecureDataDir`, `config.Load`, `CheckAdminOnly(smartctl)`, `store.Open`, `EnsureToken`, API, penjadwal (siklus langsung lalu tiap interval, berurutan, tidak pernah tumpang tindih), pengirim tiap 30 detik. Perubahan pengaturan berlaku tanpa restart. Panic dalam satu siklus dicatat dan siklus berikut tetap jalan. Penghentian selesai dalam 10 detik. Log tidak memuat serial, URL webhook, atau token.

- [ ] Tes (collector palsu, listener `127.0.0.1:0`, interval disuntik): siklus pertama segera; collector lambat tidak membuat siklus ganda; panic sekali lalu siklus berikut tersimpan; `cancel()` membuat `Run` kembali `nil` < 10 detik; port terpakai menghasilkan error dengan nomor port; log dirotasi pada 5 MB; log tidak memuat serial tes.
- [ ] Gagal, implementasikan, lolos. Commit `feat: long-running sentineld with scheduler, dispatcher and API`.

### Task 8: Instalasi service

**Files:** Create `internal/service/scm_windows.go`, `scm_linux.go`, tesnya, `packaging/linux/sentineld.service`. Modify `cmd/sentineld/main.go`, `README.md`.

CLI Windows: `sentineld install --user <DOMAIN\nama> [--smartctl <path>]`, `sentineld uninstall`. Nama service `OptimusSentinel`, akun LocalSystem, start otomatis, restart setelah 60 detik bila crash. `install` menolak bila binary atau smartctl gagal `CheckAdminOnly`, atau service sudah ada; memberi ACE baca `api.token` hanya kepada `--user`. `uninstall` menghentikan dan menghapus service, folder data tidak disentuh.

Akses ke Service Control Manager berada di balik interface agar tes tidak memasang apa pun:
```go
type manager interface { Exists(name string) (bool, error); Create(name, exe string, args []string) error; Start(name string) error; Stop(name string) error; Delete(name string) error }
```

- [ ] Tes: binary di `t.TempDir()` ditolak tanpa memanggil `Create`; service sudah ada ditolak; urutan `install` benar; `uninstall` memanggil `Stop` lalu `Delete` dan folder data tetap ada; di Linux kedua subperintah mencetak petunjuk systemd dan exit 2.
- [ ] Unit: `ExecStart=/usr/local/bin/sentineld run`, `Restart=on-failure`, `ProtectSystem=strict`, `ReadWritePaths=/var/lib/optimus-sentinel`, `NoNewPrivileges=yes`. Tidak memakai `PrivateDevices`. Tandai belum diuji.
- [ ] README: pasang, periksa, hapus, contoh `curl` API. Ganti langkah `icacls` manual dengan penjelasan bahwa program membuat foldernya sendiri.
- [ ] Gagal, implementasikan, lolos, `go test ./...`, dua build. Commit `feat: install sentineld as a service`.

### Task 9: Uji di mesin nyata (butuh izin pengguna)

Mengubah sistem: menyalin binary ke `C:\Program Files\OptimusSentinel`, membuat service, membuat `C:\ProgramData\OptimusSentinel`. Jangan mulai tanpa persetujuan untuk tiap hal itu.

- [ ] Pasang dari terminal admin, periksa `sc query OptimusSentinel` berstatus RUNNING.
- [ ] `icacls` folder data hanya memuat SYSTEM, Administrators, dan ACE baca token untuk pengguna pemasang.
- [ ] Panggil `GET /api/drives` dengan token; cocokkan dengan `smartctl -a`.
- [ ] Webhook ke penerima di `localhost`; matikan penerima, restart service, hidupkan: alert tetap terkirim.
- [ ] Restart Windows: service jalan sendiri.
- [ ] `sentineld uninstall`: service hilang, data tetap ada.
- [ ] Catat hasil di README. Linux, HDD, dan standby tetap ditandai belum diuji bila tidak tersedia.

---

## Ditunda

Banyak pesan critical untuk satu kegagalan (M6), keyakinan "tinggi" hanya dari rentang waktu (M7), counter turun tidak dicatat sebagai kejadian (M8), bobot kerusakan lama (M10), nilai ATA hilang tersimpan 0, retensi data, email, code signing.
