# Optimus Sentinel Core (Rencana 1 dari 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Perintah `sentineld once` yang membaca drive secara read-only, menyimpan histori, menilai kesehatan, membuat alert, dan mengirim webhook.

**Architecture:** Collector memanggil `smartctl`, normalizer mengubah JSON menjadi `model.Metrics`, SQLite menyimpan histori, scoring dan alert berupa fungsi murni. `internal/app` merangkai semuanya.

**Tech Stack:** Go, `modernc.org/sqlite` (tanpa cgo), `github.com/google/uuid`, smartmontools (hanya untuk uji hardware).

**Spec:** `docs/superpowers/specs/2026-12-24-optimus-sentinel-design.md`

**Rencana 2 (ditulis setelah rencana ini selesai):** service Windows dan systemd, API dan token, penyimpanan rahasia, notifikasi desktop, UI, installer.

## Global Constraints

- Read-only terhadap drive. Argumen smartctl hanya `--scan --json` dan `--json -a -n standby <device>`.
- Data tidak tersedia bernilai `nil` dan tampil "tidak tersedia". Tidak pernah diganti nol.
- Status tidak pernah berbunyi "aman".
- Satuan: byte, °C, jam, persen, waktu UTC. NVMe `data_units_*` dikali 512000.
- `RulesetVersion = "2026.12-draft"`. Bobot skor adalah heuristik awal.
- Tanpa cgo. Lisensi dependensi permisif.
- Tanpa data keluar kecuali webhook yang diisi pengguna.
- Tes tidak pernah menyentuh drive nyata. Fixture sintetis diberi nama `synthetic-*.json`.
- Root repo adalah folder `E:\01. WORKSPACE-PROJECT\06. CLAUDE`. Nama modul Go: `optimus-sentinel`.

## Review Focus

1. Dua drive dengan serial sama atau kosong: histori tidak boleh tercampur (Task 1).
2. Enclosure USB mengembalikan JSON tanpa data SMART: skor `nil`, bukan 100 (Task 4).
3. Laptop mati 10 hari lalu counter naik: kenaikan tetap terdeteksi (Task 5).
4. Drive berhenti terbaca: skor lama ditandai usang dan alert terbuka tidak di-resolve (Task 5, Task 9).
5. `critical_warning` bit 0x10 (backup memori volatile gagal): tidak boleh tampak normal (Task 4).

## Penyimpangan dari spec (perlu disetujui)

| Tambahan | Alasan |
|---|---|
| Bit 0x10 membatasi skor di 40 | Spec tidak mengaturnya |
| Pembanding tren: sampel terakhir pada atau sebelum awal jendela, bila tidak ada pakai yang tertua | Aturan spec melewatkan kenaikan saat mesin mati |
| Data lebih tua dari 24 jam: `Stale`, keyakinan rendah | Skor lama tidak boleh tampak baru |
| SATA SSD memakai ambang suhu 70/80 | Spec hanya menyebut NVMe dan HDD |
| Webhook wajib HTTPS kecuali localhost | Isi alert memuat model dan serial drive |

## File Structure

| File | Tanggung jawab |
|---|---|
| `internal/model/model.go`, `identity.go` | Tipe bersama dan identitas drive |
| `internal/normalize/normalize.go`, `nvme.go`, `ata.go` | JSON smartctl menjadi model |
| `internal/scoring/scoring.go`, `history.go`, `wear.go` | Aturan, tren, keausan |
| `internal/collector/collector.go`, `smartctl.go` | Interface dan adapter smartctl |
| `internal/store/store.go`, `migrate.go`, `migrations/0001_init.sql` | SQLite |
| `internal/alert/alert.go`, `webhook.go` | Siklus alert dan pengiriman |
| `internal/app/once.go` | Satu siklus baca, nilai, alert |
| `cmd/sentineld/main.go` | CLI |
| `testdata/smartctl/` | Fixture |

---

### Task 0: Prasyarat (butuh izin pengguna)

- [ ] **Step 1: Minta izin, lalu pasang Go.** `winget install GoLang.Go`. Verifikasi di shell baru: `go version` mencetak versi.
- [ ] **Step 2: Periksa isi folder, minta izin, lalu `git init`.** Verifikasi: `git status` menampilkan hanya `docs/`.
- [ ] **Step 3: Buat `.gitignore`** berisi `dist/`, `*.db`, `*.db-wal`, `*.db-shm`, `*.bak-*`, `testdata/private/`.
- [ ] **Step 4: `go mod init optimus-sentinel`**, lalu commit `chore: initialize repository`.

### Task 1: Model dan identitas drive

**Files:** Create `internal/model/model.go`, `internal/model/identity.go`; Test `internal/model/identity_test.go`

**Interfaces (Produces):**

```go
type Protocol string   // "NVMe", "ATA"
type Kind string       // "SSD", "HDD", "unknown"
type ReadStatus string // "ok", "standby", "failed"

type Device struct {
    ID, Model, Serial, Firmware, WWN, Path string
    Protocol       Protocol
    Kind           Kind
    CapacityBytes  *uint64
    RatingTBWBytes *uint64
    WeakIdentity   bool
}

type Metrics struct {
    TemperatureC, TempWarnC, TempCritC                *int
    PercentageUsed, AvailableSparePct, SpareThreshold *int
    PowerOnHours, PowerCycles, BytesWritten, BytesRead *uint64
    MediaErrors, ErrorLogEntries, UnsafeShutdowns      *uint64
    ReallocatedSectors, ReportedUncorrect              *uint64
    PendingSectors, OfflineUncorrectable, CRCErrors    *uint64
    CriticalWarning                                    *uint8
    SmartPassed, PrefailBelowThreshold                 *bool
}

type Snapshot struct {
    DeviceID, Firmware string
    TakenAt            time.Time
    Status             ReadStatus
    Metrics            Metrics
}

type ATAAttribute struct {
    ID, Value, Worst, Thresh int
    Name, WhenFailed         string
    Raw                      uint64
    Prefail                  bool
}

func Ptr[T any](v T) *T
func IdentityKeys(devs []Device) (keys []string, weak []bool)
```

- [ ] **Step 1: Tulis tes yang gagal**

```go
func TestIdentityKeys(t *testing.T) {
    keys, weak := IdentityKeys([]Device{
        {Model: "A", Serial: "1", Path: "/dev/sda"},
        {Model: "B", Serial: "X", Path: "/dev/sdb"},
        {Model: "B", Serial: "X", Path: "/dev/sdc"},
        {Model: "C", Serial: "", WWN: "w9", Path: "/dev/sdd"},
        {Model: "D", Serial: "", Path: "/dev/sde"},
    })
    want := []string{"A|1", "B|X|/dev/sdb", "B|X|/dev/sdc", "C|wwn:w9", "D|path:/dev/sde"}
    if !slices.Equal(keys, want) {
        t.Fatalf("keys = %v", keys)
    }
    if !slices.Equal(weak, []bool{false, true, true, false, true}) {
        t.Fatalf("weak = %v", weak)
    }
}
```

- [ ] **Step 2:** `go test ./internal/model` gagal karena `IdentityKeys` belum ada.
- [ ] **Step 3:** Implementasikan tipe dan `IdentityKeys` persis seperti di atas.
- [ ] **Step 4:** `go test ./internal/model` lolos.
- [ ] **Step 5:** Commit `feat: add domain model and drive identity`.

### Task 2: Normalizer NVMe

**Files:** Create `internal/normalize/normalize.go`, `nvme.go`, `testdata/smartctl/synthetic-nvme.json`; Test `internal/normalize/nvme_test.go`

**Interfaces:**
- Consumes: `model.*`
- Produces: `type Result struct { Device model.Device; Metrics model.Metrics; Attributes []model.ATAAttribute }` dan `func Parse(raw []byte) (Result, error)`

Kunci JSON: `device.protocol`, `model_name`, `serial_number`, `firmware_version`, `user_capacity.bytes`, `smart_status.passed`, `temperature.current`, `nvme_composite_temperature_threshold.{warning,critical}` (nama kunci ini diverifikasi di Task 11), `nvme_smart_health_information_log.*`. Angka dibaca dengan `json.Number`; nilai di luar `uint64` menjadi `nil`.

- [ ] **Step 1: Buat fixture** dengan model `SYNTHETIC NVME`, serial `SYN0001`, `percentage_used: 3`, `data_units_written: 1000`, `media_errors: 0`, `temperature.current: 41`, tanpa ambang suhu.
- [ ] **Step 2: Tulis tes yang gagal**

```go
func TestParseNVMe(t *testing.T) {
    r, err := Parse(fixture(t, "synthetic-nvme.json")) // helper: os.ReadFile dari testdata/smartctl
    must(t, err)
    m := r.Metrics
    eq(t, *m.BytesWritten, uint64(512_000_000)) // helper eq: fail bila beda
    eq(t, *m.PercentageUsed, 3)
    eq(t, *m.MediaErrors, uint64(0))
    eq(t, m.TempWarnC == nil, true)
    eq(t, m.ReallocatedSectors == nil, true)
    eq(t, r.Device.Kind, model.Kind("SSD"))
}

func TestParseOversizedCounterIsUnavailable(t *testing.T) {
    r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_smart_health_information_log":{"data_units_written":99999999999999999999999}}`))
    must(t, err)
    eq(t, r.Metrics.BytesWritten == nil, true)
}

func TestParseRejectsBrokenJSON(t *testing.T) {
    if _, err := Parse([]byte(`{`)); err == nil {
        t.Fatal("want error")
    }
}
```

Perkalian `data_units` yang melampaui `uint64` juga menghasilkan `nil`.

- [ ] **Step 3:** `go test ./internal/normalize` gagal.
- [ ] **Step 4:** Implementasikan `Parse` dan cabang NVMe.
- [ ] **Step 5:** Tes lolos. Commit `feat: normalize NVMe smartctl output`.

### Task 3: Normalizer ATA/SATA

**Files:** Create `internal/normalize/ata.go`, `testdata/smartctl/synthetic-ata-hdd.json`; Test `internal/normalize/ata_test.go`

**Interfaces:** Consumes `normalize.Parse`, `Result`. Produces cabang ATA pada `Parse`.

Pemetaan: 5, 187, 197, 198, 199 dari `ata_smart_attributes.table[].raw.value`; jam dari `power_on_time.hours`; siklus dari `power_cycle_count`; `rotation_rate` 0 berarti SSD, lebih dari 0 berarti HDD, tidak ada berarti unknown. `PrefailBelowThreshold` benar bila ada atribut `flags.prefailure` dengan `when_failed == "now"`. 241, 242, dan atribut wear tidak dipetakan (tabel vendor masih kosong).

- [ ] **Step 1: Buat fixture** HDD 7200 rpm dengan atribut 5 raw 0, 197 raw 8, 198 raw 0, 241 raw 12345. Atribut 187 sengaja tidak ada.
- [ ] **Step 2: Tulis tes yang gagal**

```go
func TestParseATA(t *testing.T) {
    r, err := Parse(fixture(t, "synthetic-ata-hdd.json"))
    must(t, err)
    m := r.Metrics
    eq(t, *m.PendingSectors, uint64(8))
    eq(t, *m.ReallocatedSectors, uint64(0))
    eq(t, m.ReportedUncorrect == nil, true)
    eq(t, m.BytesWritten == nil, true)
    eq(t, m.PercentageUsed == nil, true)
    eq(t, r.Device.Kind, model.Kind("HDD"))
    eq(t, len(r.Attributes), 4)
}
```

- [ ] **Step 3:** Tes gagal.
- [ ] **Step 4:** Implementasikan.
- [ ] **Step 5:** Tes lolos. Commit `feat: normalize ATA smartctl output`.

### Task 4: Scoring, aturan atas nilai terbaru

**Files:** Create `internal/scoring/scoring.go`; Test `internal/scoring/scoring_test.go`

**Interfaces:**
- Consumes: `model.*`
- Produces:

```go
const RulesetVersion = "2026.12-draft"
type Status string     // "no_issues", "attention", "elevated_risk", "critical", "unknown"
type Confidence string // "high", "medium", "low"
type Reason struct {
    RuleID, Message string
    Penalty         int
    Cap             *int
    Value           uint64
}
type Input struct {
    Device  model.Device
    History []model.Snapshot // urut waktu naik
    Now     time.Time
}
type Assessment struct {
    Score          *int
    Status         Status
    Confidence     Confidence
    Stale          bool
    Reasons        []Reason
    Wear           WearEstimate // diisi di Task 6
    RulesetVersion string
}
func Assess(in Input) Assessment
```

RuleID dan nilai (dari spec bagian 7):

| RuleID | Kondisi | Cap / penalti |
|---|---|---|
| `smart_failed` | SmartPassed false | cap 10 |
| `nvme_reliability` | CriticalWarning & 0x0C | cap 15 |
| `ata_prefail` | PrefailBelowThreshold | cap 20 |
| `spare_below_threshold` | spare < ambang, atau bit 0x01 | cap 25 |
| `nvme_backup_failed` | bit 0x10 | cap 40 |
| `wear_used` | 80..99: `(p-80)*25/19`; >= 100: 35 | penalti |
| `spare_low` | spare - ambang <= 10 | 20 |
| `media_errors` | > 0 | 10 |
| `realloc` | > 0 | 10 |
| `pending` | > 0 | 20 |
| `offline_uncorrectable` | > 0 | 20 |
| `reported_uncorrect` | > 0 | 10 |

`Score = max(0, min(100 - jumlah penalti, cap terendah))`. Status: >=85 `no_issues`, >=65 `attention`, >=40 `elevated_risk`, sisanya `critical`, `nil` berarti `unknown`. Skor `nil` bila semua metrik kunci hilang dan tidak ada cap. Metrik kunci NVMe: PercentageUsed, AvailableSparePct, MediaErrors, CriticalWarning. ATA: ReallocatedSectors, PendingSectors, OfflineUncorrectable. `Message` berbahasa Indonesia dan memuat angkanya.

- [ ] **Step 1: Tulis tes yang gagal**

```go
var now = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

func nvme(m model.Metrics) Input {
    return Input{Device: model.Device{Protocol: "NVMe", Kind: "SSD"}, Now: now,
        History: []model.Snapshot{{TakenAt: now, Status: "ok", Metrics: m}}}
}

func healthy() model.Metrics {
    p := model.Ptr[int]
    return model.Metrics{PercentageUsed: p(3), AvailableSparePct: p(100), SpareThreshold: p(10),
        MediaErrors: model.Ptr(uint64(0)), CriticalWarning: model.Ptr(uint8(0)), SmartPassed: model.Ptr(true)}
}

func TestAssessRules(t *testing.T) {
    cases := []struct {
        name string
        edit func(*model.Metrics)
        want int
    }{
        {"healthy", func(m *model.Metrics) {}, 100},
        {"smart failed", func(m *model.Metrics) { m.SmartPassed = model.Ptr(false) }, 10},
        {"read only", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x08)) }, 15},
        {"backup failed", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x10)) }, 40},
        {"used 99", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(99) }, 75},
        {"used 100", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(100) }, 65},
        {"spare low", func(m *model.Metrics) { m.AvailableSparePct = model.Ptr(20) }, 80},
        {"spare below", func(m *model.Metrics) { m.AvailableSparePct = model.Ptr(9) }, 25},
        {"media errors", func(m *model.Metrics) { m.MediaErrors = model.Ptr(uint64(2)) }, 90},
    }
    for _, c := range cases {
        m := healthy()
        c.edit(&m)
        got := Assess(nvme(m))
        if got.Score == nil || *got.Score != c.want {
            t.Errorf("%s: score = %v, want %d", c.name, got.Score, c.want)
        }
    }
}

func TestNoKeyMetricsMeansUnknown(t *testing.T) {
    got := Assess(nvme(model.Metrics{SmartPassed: model.Ptr(true)}))
    if got.Score != nil || got.Status != "unknown" {
        t.Fatalf("got %v %s", got.Score, got.Status)
    }
}

func TestEmptyHistoryIsUnknown(t *testing.T) {
    got := Assess(Input{Now: now})
    if got.Score != nil || got.Status != "unknown" {
        t.Fatalf("got %v %s", got.Score, got.Status)
    }
}
```

- [ ] **Step 2:** `go test ./internal/scoring` gagal.
- [ ] **Step 3:** Implementasikan `Assess` memakai sampel `ok` terakhir.
- [ ] **Step 4:** Tes lolos.
- [ ] **Step 5:** Commit `feat: score latest drive metrics`.

### Task 5: Tren, suhu, keyakinan, data usang

**Files:** Create `internal/scoring/history.go`; Modify `scoring.go`; Test `internal/scoring/history_test.go`

**Interfaces:** Consumes `Assess`, `Input`. Produces `func baseline(h []model.Snapshot) []model.Snapshot` (hanya `ok`; dipotong pada perubahan firmware atau counter turun).

| RuleID | Kondisi | Penalti |
|---|---|---|
| `media_errors_rising` | naik, 7 hari | 30 |
| `realloc_rising` | naik, 30 hari | 20 |
| `pending_rising` | naik, 7 hari | 15 |
| `reported_uncorrect_rising` | naik, 30 hari | 15 |
| `crc_rising` | naik, 7 hari; pesan menyebut kabel atau koneksi | 5 |
| `temp_warning` | 3 sampel terakhir > ambang peringatan | 10 |
| `temp_critical` | 3 sampel terakhir > ambang kritis (menggantikan `temp_warning`) | 25 |

Ambang dari drive; bila tidak ada: SSD 70/80, HDD 50/60, pesan menyebut "ambang default". Keyakinan: rentang baseline >= 30 hari `high`, >= 7 `medium`, selain itu `low`; juga `low` bila ada metrik kunci hilang, `WeakIdentity`, atau `Stale` (sampel `ok` terakhir lebih tua dari 24 jam).

- [ ] **Step 1: Tulis tes yang gagal**

```go
// series membuat Input dari pasangan (umur dalam hari, metrik), tertua dulu.
type pt struct {
    daysAgo int
    m       model.Metrics
}

func series(pts ...pt) Input { /* seperti nvme(), satu Snapshot "ok" per pt */ }

func media(n uint64) model.Metrics { m := healthy(); m.MediaErrors = &n; return m }
func temp(c int) model.Metrics     { m := healthy(); m.TemperatureC = &c; return m }

func TestRisingAcrossPowerOffGap(t *testing.T) {
    got := Assess(series(pt{10, media(0)}, pt{0, media(1)}))
    eq(t, *got.Score, 60) // 10 + 30
}

func TestCounterDropResetsBaseline(t *testing.T) {
    got := Assess(series(pt{40, media(5)}, pt{1, media(0)}, pt{0, media(0)}))
    eq(t, *got.Score, 100)
    eq(t, got.Confidence, Confidence("low"))
}

func TestTemperatureNeedsThreeSamples(t *testing.T) {
    eq(t, *Assess(series(pt{0, temp(75)}, pt{0, temp(75)})).Score, 100)
    eq(t, *Assess(series(pt{0, temp(75)}, pt{0, temp(75)}, pt{0, temp(75)})).Score, 90)
}

func TestConfidenceAndStale(t *testing.T) {
    eq(t, Assess(series(pt{30, healthy()}, pt{0, healthy()})).Confidence, Confidence("high"))
    eq(t, Assess(series(pt{7, healthy()}, pt{0, healthy()})).Confidence, Confidence("medium"))
    old := Assess(series(pt{32, healthy()}, pt{2, healthy()}))
    eq(t, old.Stale, true)
    eq(t, old.Confidence, Confidence("low"))
}
```

- [ ] **Step 2:** Tes gagal.
- [ ] **Step 3:** Implementasikan. Pembanding tren: sampel terakhir dengan waktu <= `Now - jendela`; bila tidak ada, sampel tertua baseline.
- [ ] **Step 4:** `go test ./internal/scoring` lolos.
- [ ] **Step 5:** Commit `feat: add trend, temperature and confidence rules`.

### Task 6: Perkiraan keausan

**Files:** Create `internal/scoring/wear.go`; Test `internal/scoring/wear_test.go`

**Interfaces:** Produces

```go
type WearEstimate struct {
    Available, OverFiveYears bool
    MinDays, MaxDays         int
    Method, Reason           string // Method: "percentage_used" atau "tbw"
}
func estimateWear(d model.Device, h []model.Snapshot) WearEstimate
```

Algoritma `percentage_used`: titik = waktu pertama tiap nilai baru terlihat, tanpa sampel awal. Kemiringan = median Theil-Sen antar titik. Batas bawah dan atas = kuartil 25 dan 75, dilebarkan minimal ±25% dari median karena nilai vendor berupa bilangan bulat. Syarat: rentang >= 30 hari dan kenaikan >= 2. Cara TBW dipakai bila cara pertama tidak tersedia: laju = selisih `BytesWritten` / selisih hari, rentang laju ±25%. `OverFiveYears` bila `MinDays > 1826`. HDD selalu tidak tersedia. Setiap hasil tidak tersedia mengisi `Reason`.

- [ ] **Step 1: Tulis tes yang gagal**

```go
func used(p int) model.Metrics { m := healthy(); m.PercentageUsed = &p; return m }
func written(b uint64) model.Metrics { m := healthy(); m.BytesWritten = &b; return m }

func TestWearFromPercentageUsed(t *testing.T) {
    in := series(pt{40, used(10)}, pt{20, used(11)}, pt{0, used(12)})
    w := Assess(in).Wear
    eq(t, w.Available, true)
    eq(t, w.MinDays, 1408)
    eq(t, w.MaxDays, 2346)
}

func TestWearFromTBW(t *testing.T) {
    in := series(pt{30, written(297e12)}, pt{0, written(300e12)})
    in.Device.RatingTBWBytes = model.Ptr(uint64(600e12))
    w := Assess(in).Wear
    eq(t, w.Method, "tbw")
    eq(t, w.MinDays, 2400)
    eq(t, w.MaxDays, 4000)
    eq(t, w.OverFiveYears, true)
}

func TestWearUnavailable(t *testing.T) {
    short := Assess(series(pt{5, used(10)}, pt{0, used(12)})).Wear
    eq(t, short.Available, false)
    eq(t, short.Reason != "", true)
    hdd := series(pt{40, used(10)}, pt{20, used(11)}, pt{0, used(12)})
    hdd.Device.Kind = "HDD"
    eq(t, Assess(hdd).Wear.Available, false)
}
```

- [ ] **Step 2:** Tes gagal.
- [ ] **Step 3:** Implementasikan dan panggil dari `Assess`.
- [ ] **Step 4:** Tes lolos.
- [ ] **Step 5:** Commit `feat: estimate remaining SSD wear`.

### Task 7: Collector smartctl

**Files:** Create `internal/collector/collector.go`, `smartctl.go`; Test `smartctl_test.go`

**Interfaces:** Produces

```go
type DeviceRef struct{ Name, Type, Protocol string }
type RawReading struct {
    JSON     []byte
    ExitCode int
}
type Collector interface {
    Scan(ctx context.Context) ([]DeviceRef, error)
    Read(ctx context.Context, ref DeviceRef) (RawReading, error)
}
type Runner func(ctx context.Context, path string, args ...string) (stdout []byte, exit int, err error)
var ErrStandby = errors.New("drive in standby")
func NewSmartctl(absPath string, run Runner) (*Smartctl, error) // run nil = os/exec
```

Aturan: path relatif ditolak. Nama device harus cocok `^/dev/[A-Za-z0-9/_,]+$`. Timeout 30 detik per panggilan. Exit bit 0x02 dengan pesan memuat `STANDBY` menjadi `ErrStandby`; bit 0x01 atau 0x02 lainnya menjadi error yang memuat `smartctl.messages`; bit lain bukan error. Perilaku `-n standby` diverifikasi di hardware pada Task 11.

- [ ] **Step 1: Tulis tes yang gagal**

```go
func fake(out string, exit int, got *[]string) Runner {
    return func(_ context.Context, _ string, a ...string) ([]byte, int, error) {
        *got = a
        return []byte(out), exit, nil
    }
}

func TestReadArgsAndExitBits(t *testing.T) {
    var args []string
    c, _ := NewSmartctl(absBin, fake(`{}`, 0x08, &args)) // absBin := filepath.Join(os.TempDir(), "smartctl")
    _, err := c.Read(context.Background(), DeviceRef{Name: "/dev/sda"})
    must(t, err)
    eq(t, strings.Join(args, " "), "--json -a -n standby /dev/sda")
}

func TestReadStandby(t *testing.T) {
    var args []string
    c, _ := NewSmartctl(absBin, fake(`{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)"}]}}`, 0x02, &args))
    _, err := c.Read(context.Background(), DeviceRef{Name: "/dev/sda"})
    eq(t, errors.Is(err, ErrStandby), true)
}

func TestRejectsUnsafeInput(t *testing.T) {
    var args []string
    if _, err := NewSmartctl("smartctl", nil); err == nil {
        t.Fatal("relative path accepted")
    }
    c, _ := NewSmartctl(absBin, fake(`{}`, 0, &args))
    for _, n := range []string{"-t", "/dev/sda -t long", "../x", ""} {
        if _, err := c.Read(context.Background(), DeviceRef{Name: n}); err == nil {
            t.Fatalf("%q accepted", n)
        }
    }
    eq(t, len(args), 0)
}
```

Tambahkan `TestScan` (JSON `{"devices":[{"name":"/dev/sda","type":"sat","protocol":"ATA"}]}` menghasilkan satu `DeviceRef`, argumen `--scan --json`) dan `TestReadTimeout` (Runner menunggu `ctx.Done()`, `Read` dengan context 10 ms mengembalikan error).

- [ ] **Step 2:** `go test ./internal/collector` gagal.
- [ ] **Step 3:** Implementasikan.
- [ ] **Step 4:** Tes lolos.
- [ ] **Step 5:** Commit `feat: add read-only smartctl collector`.

### Task 8: Store SQLite

**Files:** Create `internal/store/store.go`, `migrate.go`, `migrations/0001_init.sql`; Test `store_test.go`

**Interfaces:**
- Consumes: `model.*`, `scoring.Assessment`
- Produces (termasuk tipe alert di `internal/alert`, dibuat di task ini agar store bisa menyimpannya):

```go
// internal/alert/alert.go
type Severity int // Info=1, Warning=2, Critical=3
type State string // "open", "acknowledged", "resolved"
type Alert struct {
    ID                   int64
    DeviceID, RuleID     string
    Severity             Severity
    State                State
    Message              string
    Value                uint64
    OKStreak             int
    OpenedAt             time.Time
    ResolvedAt, LastNotifiedAt time.Time // zero = belum
}

// internal/store
func Open(path string) (*Store, error)
func (s *Store) Close() error
func (s *Store) UpsertDevice(key string, d model.Device) (id string, isNew bool, err error)
func (s *Store) SaveSnapshot(sn model.Snapshot, attrs []model.ATAAttribute, raw []byte) error
func (s *Store) History(deviceID string, since time.Time) ([]model.Snapshot, error)
func (s *Store) SaveAssessment(deviceID string, at time.Time, a scoring.Assessment) error
func (s *Store) ActiveAlerts(deviceID string) ([]alert.Alert, error)
func (s *Store) SaveAlert(a *alert.Alert) error // ID 0 = insert
func (s *Store) RecordDelivery(alertID int64, channel string, ok bool, attempt int, at time.Time) error
```

Skema mengikuti spec bagian 6. Aktifkan WAL dan foreign keys. `raw_readings` disimpan gzip, sekali per hari UTC atau bila `smart_passed`, `critical_warning`, atau counter error berubah. Indeks unik parsial pada `alerts(device_id, rule_id) WHERE state != 'resolved'`. Sebelum migrasi pada database berversi > 0: `VACUUM INTO '<path>.bak-v<versi>-<timestamp>'`; file yang ada tidak ditimpa. Database berversi lebih baru dari aplikasi ditolak.

- [ ] **Step 1: Tulis tes yang gagal**, masing-masing dengan `t.TempDir()`:
  - `TestSnapshotRoundTripKeepsNil`: field `nil` tetap `nil`, field 0 tetap 0 setelah `History`.
  - `TestUpsertDeviceStableID`: key sama mengembalikan id sama, `isNew` true lalu false.
  - `TestRawStoredOncePerDay`: dua snapshot identik di hari sama menghasilkan 1 baris `raw_readings`.
  - `TestOneActiveAlertPerRule`: insert kedua untuk `(device, rule)` yang sama gagal.
  - `TestMigrationBacksUpBeforeUpgrade`: buka dengan migrasi v1, isi satu device, buka dengan `fstest.MapFS` berisi v1 dan v2 lewat `openWithMigrations(path, fsys)`. Pastikan satu file `.bak-v1-*` ada, bisa dibuka dengan migrasi v1, dan berisi device tersebut.
  - `TestNewerSchemaRejected`: database v2 dibuka dengan migrasi v1 menghasilkan error.
- [ ] **Step 2:** `go test ./internal/store` gagal.
- [ ] **Step 3:** `go get modernc.org/sqlite github.com/google/uuid`, lalu implementasikan.
- [ ] **Step 4:** Tes lolos.
- [ ] **Step 5:** Commit `feat: add SQLite store with backed-up migrations`.

### Task 9: Siklus alert

**Files:** Modify `internal/alert/alert.go`; Test `internal/alert/alert_test.go`

**Interfaces:**
- Consumes: `scoring.Assessment`
- Produces:

```go
type EvalInput struct {
    DeviceID                   string
    Assessment                 scoring.Assessment
    FailedReads                int // gagal berturut-turut, standby tidak dihitung
    NewDevice, FirmwareChanged bool
    Now                        time.Time
}
func Evaluate(active []Alert, in EvalInput) (changed []Alert, notify []Alert)
```

Pemetaan: critical untuk reason ber-`Cap`, `temp_critical`, `score_critical` (skor < 40). Warning untuk `*_rising`, `pending`, `offline_uncorrectable`, `temp_warning`, `score_low` (skor < 65), `unreadable` (`FailedReads >= 3`). Info untuk `device_new` dan `firmware_changed`, dibuat langsung `resolved` dan dinotifikasi sekali. Notifikasi ulang: severity naik atau `Value` bertambah (state kembali `open`), atau critical belum acknowledged dan sudah 24 jam. Resolve setelah 3 evaluasi tanpa kondisi. `OKStreak` tidak bertambah bila skor `nil`, `Stale`, atau `FailedReads > 0`.

- [ ] **Step 1: Tulis tes yang gagal**

```go
func in(at time.Time, rs ...scoring.Reason) EvalInput {
    score := 70
    return EvalInput{DeviceID: "d", Now: at, Assessment: scoring.Assessment{Score: &score, Reasons: rs}}
}
func pending(v uint64) scoring.Reason { return scoring.Reason{RuleID: "pending", Value: v, Penalty: 20} }

func TestDedupAndEscalation(t *testing.T) {
    a, n := Evaluate(nil, in(t0, pending(8)))
    eq(t, len(n), 1)
    a, n = Evaluate(a, in(t0.Add(time.Hour), pending(8)))
    eq(t, len(n), 0)
    a[0].State = "acknowledged"
    a, n = Evaluate(a, in(t0.Add(2*time.Hour), pending(9)))
    eq(t, len(n), 1)
    eq(t, a[0].State, State("open"))
}

func TestResolveNeedsThreeGoodSamples(t *testing.T) {
    a, _ := Evaluate(nil, in(t0, pending(8)))
    for i := 1; i <= 2; i++ {
        a, _ = Evaluate(a, in(t0))
        eq(t, a[0].State, State("open"))
    }
    a, _ = Evaluate(a, in(t0))
    eq(t, a[0].State, State("resolved"))
}

func TestUnreadableDoesNotResolve(t *testing.T) {
    a, _ := Evaluate(nil, in(t0, pending(8)))
    for i := 0; i < 5; i++ {
        x := in(t0)
        x.Assessment.Stale, x.FailedReads = true, 3
        changed, _ := Evaluate(a, x)
        a = merge(a, changed) // helper tes: timpa berdasarkan RuleID
    }
    eq(t, byRule(a, "pending").State, State("open"))
    eq(t, byRule(a, "unreadable").Severity, Warning)
}
```

`changed` selalu memuat semua alert aktif beserta yang baru. Tambahkan `TestCriticalReminderAfter24h` (reason `smart_failed` dengan `Cap`: 23 jam tanpa notifikasi, 24 jam satu notifikasi).

- [ ] **Step 2:** Tes gagal.
- [ ] **Step 3:** Implementasikan.
- [ ] **Step 4:** `go test ./internal/alert` lolos.
- [ ] **Step 5:** Commit `feat: add alert lifecycle and deduplication`.

### Task 10: Webhook

**Files:** Create `internal/alert/webhook.go`; Test `webhook_test.go`

**Interfaces:** Produces

```go
type Webhook struct {
    URL    string
    Secret []byte
    Client *http.Client
    Sleep  func(context.Context, time.Duration) error
}
func (w Webhook) Send(ctx context.Context, a Alert, dev model.Device) (attempts int, err error)
```

Payload JSON: `schema_version: 1`, `severity`, `rule_id`, `state`, `message`, `opened_at`, `device{id,model,serial}`. Header `X-Sentinel-Signature: sha256=<hex HMAC-SHA256 body>`. Jeda ulang 1, 5, 30 menit (maksimal 4 percobaan) untuk error jaringan, 429, dan 5xx. 4xx lain langsung gagal. Redirect tidak diikuti. Timeout 10 detik. HTTP biasa hanya untuk `localhost` dan `127.0.0.1`. Secret tidak pernah muncul di pesan error atau log.

- [ ] **Step 1: Tulis tes yang gagal** memakai `httptest.Server` dan `Sleep` palsu:
  - `TestSignature`: server menghitung ulang HMAC dan cocok.
  - `TestRetryThenSuccess`: 500, 500, 200 menghasilkan `attempts == 3`, jeda `[1m, 5m]`.
  - `TestNoRetryOn400`: `attempts == 1`, error.
  - `TestRejectsPlainHTTPRemote`: URL `http://example.com` gagal dengan `attempts == 0`.
- [ ] **Step 2:** Tes gagal.
- [ ] **Step 3:** Implementasikan.
- [ ] **Step 4:** Tes lolos.
- [ ] **Step 5:** Commit `feat: deliver alerts over signed webhook`.

### Task 11: Pipeline, CLI, dan uji hardware

**Files:** Create `internal/app/once.go`, `cmd/sentineld/main.go`, `README.md`; Test `internal/app/once_test.go`

**Interfaces:**
- Consumes: semua task sebelumnya
- Produces:

```go
type Notifier interface {
    Send(ctx context.Context, a alert.Alert, d model.Device) (int, error)
}
type App struct {
    Collector collector.Collector
    Store     *store.Store
    Notifier  Notifier // boleh nil
    Now       func() time.Time
}
type DeviceReport struct {
    Device     model.Device
    Status     model.ReadStatus
    Assessment scoring.Assessment
    Err        error
}
func (a *App) RunOnce(ctx context.Context) ([]DeviceReport, error)
```

`FailedReads` dihitung dari snapshot terakhir di store. Kegagalan satu drive atau webhook tidak menghentikan drive lain. Notifikasi dikirim setelah semua drive dibaca dan disimpan, karena percobaan ulang webhook bisa memakan 36 menit. `Sleep` nil berarti jeda nyata yang berhenti saat context dibatalkan. CLI: `sentineld once --db <path> --smartctl <path absolut> [--webhook <url>]`; secret dibaca dari env `SENTINEL_WEBHOOK_SECRET`. Keluaran per drive: model, status, skor atau "tidak tersedia", keyakinan, alasan.

- [ ] **Step 1: Tulis tes yang gagal** dengan collector palsu:
  - `TestRunOnceStoresAndAlerts`: fixture NVMe dan HDD menghasilkan 2 laporan; HDD punya alert `pending`; siklus kedua tidak mengirim notifikasi baru.
  - `TestOneBadDriveDoesNotStopOthers`: `Read` pertama error, laporan kedua tetap ada.
  - `TestThreeFailuresRaiseUnreadable`: tiga siklus gagal membuat satu alert `unreadable`.
  - `TestStandbyIsNotFailure`: tiga siklus `ErrStandby` tanpa alert.
- [ ] **Step 2:** Tes gagal.
- [ ] **Step 3:** Implementasikan `RunOnce`, CLI, dan README (build, izin admin, perintah, batasan).
- [ ] **Step 4:** `go test ./...` dan `go vet ./...` lolos. `go build -o dist/sentineld.exe ./cmd/sentineld` berhasil. `GOOS=linux CGO_ENABLED=0 go build ./cmd/sentineld` berhasil.
- [ ] **Step 5:** Commit `feat: add one-shot monitoring command`.
- [ ] **Step 6: Minta izin**, lalu pasang smartmontools dan jalankan di terminal admin dengan database di folder sementara. Bandingkan nilai tampil dengan `smartctl -a`. Periksa nama kunci ambang suhu dan perilaku `-n standby`.
- [ ] **Step 7: Simpan hasil baca nyata** sebagai fixture setelah serial dan WWN diganti. Pengguna memeriksa file sebelum commit. Perbaiki normalizer bila kunci berbeda, dengan tes dulu. Catat di README apa yang teruji dan belum (Linux, SATA, bila belum ada perangkatnya).
