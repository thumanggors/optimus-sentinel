# Optimus Sentinel: Dokumen Desain

Tanggal: 2026-12-24
Status: draft, menunggu persetujuan

## 1. Tujuan

Optimus Sentinel memberi peringatan dini sebelum SSD atau HDD bermasalah. Pengguna tidak perlu memahami atribut SMART. Setiap penilaian disertai alasan dan tingkat keyakinan.

Pengguna awal: power user, tim IT kecil, dan kreator dengan data besar di workstation.

### Sasaran

- Membaca kesehatan NVMe dan SATA di Windows dan Linux.
- Menyimpan histori lokal dan menilai tren, bukan hanya nilai saat ini.
- Menghasilkan Health Score 0 sampai 100, keyakinan, alasan, dan perkiraan sisa keausan bila datanya cukup.
- Mengirim alert desktop, webhook, dan email tanpa banjir duplikat.
- Menyediakan installer `.exe` dan aplikasi berjendela sendiri di Windows.

### Di luar lingkup

- macOS (menyusul).
- Self-test, secure erase, update firmware, atau perbaikan drive.
- Backup atau pemulihan data.
- Backend SaaS (desain hanya disiapkan).
- Pemantauan RAID controller tingkat lanjut.

### Anti-sasaran

Produk dianggap gagal bila salah satu terjadi:

- Menampilkan angka karangan untuk data yang tidak tersedia.
- Menyatakan drive "aman".
- Menulis ke drive yang dipantau.
- Mengirim data keluar tanpa opt-in.
- Membanjiri pengguna dengan alert berulang.

## 2. Batasan

- Akses SMART umumnya butuh admin atau root (belum diuji di mesin pengembangan).
- Service Windows berjalan di session 0 dan tidak bisa menampilkan notifikasi desktop.
- Drive tidak melaporkan rating TBW lewat SMART/NVMe standar.
- Sebagian enclosure USB dan mode RAID menyembunyikan SMART.
- Tim kecil, tanpa infrastruktur cloud.

## 3. Pendekatan

| Pendekatan | Untung | Rugi |
|---|---|---|
| **1. Go + UI web, jendela WebView2 (dipilih)** | Satu bahasa backend, UI bisa dipakai ulang untuk SaaS, server headless terlayani | Port lokal harus diamankan |
| 2. Go daemon + UI Tauri | Terasa native | Menambah Rust, build lebih berat |
| 3. .NET 8 + Avalonia | Satu bahasa, integrasi Windows kuat | UI sulit dipakai ulang di web, runtime ikut dibundel |

Model eksekusi dipilih pengguna: service/daemon elevated dengan UI tanpa privilege. Pengguna juga meminta format `.exe` dan menyetujui pendekatan 1 dengan jendela sendiri.

## 4. Arsitektur

```mermaid
flowchart LR
  subgraph priv["sentineld (SYSTEM / root)"]
    SCH[Scheduler] --> COL[Collector]
    COL --> NOR[Normalizer]
    NOR --> DB[(SQLite)]
    DB --> SCO[Scoring]
    SCO --> ALE[Alert manager]
    ALE --> DB
    ALE --> OUT[Webhook / email]
    API[API 127.0.0.1 + token] --> DB
  end
  COL -->|proses terpisah, argumen read-only| SC[smartctl]
  SC --> DRV[(Drive)]
  subgraph user["sesi pengguna"]
    APP[sentinel.exe: jendela, tray, notifikasi]
  end
  APP <--> API
```

### Komponen

| Komponen | Tanggung jawab | Bergantung pada |
|---|---|---|
| Collector | Menemukan drive dan mengambil data mentah | smartctl |
| Normalizer | Mengubah data mentah menjadi skema seragam | tidak ada I/O |
| Store | Menyimpan dan membaca histori | SQLite |
| Scoring | Fungsi murni: histori menjadi penilaian | tidak ada I/O |
| Alert manager | Deduplikasi, siklus hidup, pengiriman | Store, notifier |
| API | Melayani UI dan notifier | Store |
| App | Jendela, tray, notifikasi | API |

Normalizer dan Scoring tidak melakukan I/O, sehingga bisa diuji penuh tanpa hardware.

### Stack

| Pilihan | Alasan | Alternatif yang ditolak |
|---|---|---|
| Go | Satu binary, cross-compile mudah, service Windows dan systemd didukung | Rust: lebih lambat dikerjakan tim kecil |
| SQLite (driver tanpa cgo, `modernc.org/sqlite`) | Volume data kecil, tanpa server, satu file | DB time-series: proses tambahan tanpa manfaat di skala ini |
| `smartctl --json` | Cakupan perangkat matang, output terstruktur | Native ioctl: dua implementasi per OS dan per protokol |
| React + TypeScript + Vite, grafik uPlot | UI bisa dipakai ulang, uPlot ringan untuk deret waktu | Server-side HTML: grafik interaktif lebih sulit |
| Inno Setup | Installer `.exe` sederhana | WiX/MSI: dibutuhkan bila ada permintaan deploy enterprise |

## 5. Collector

Satu interface, sehingga OS atau sumber data baru tidak mengubah inti:

```go
type Collector interface {
    Scan(ctx context.Context) ([]DeviceRef, error)
    Read(ctx context.Context, ref DeviceRef) (RawReading, error)
}
```

Aturan:

- Argumen smartctl diambil dari daftar tetap: `--scan --json`, dan `--json -a -n standby <device>`.
- `-n standby` mencegah HDD yang sedang tidur dibangunkan. Hasilnya dicatat sebagai "dilewati", bukan error.
- Nama device hanya berasal dari hasil scan. Input dari API tidak pernah diteruskan ke smartctl.
- smartctl dipanggil lewat path absolut yang hanya bisa ditulis admin, bukan dari `PATH`.
- Exit code smartctl berupa bitmask. Nilai bukan nol tidak otomatis berarti gagal; JSON tetap diurai.
- Tiap pembacaan punya timeout. Satu drive macet tidak menahan drive lain.
- Perbedaan Windows dan Linux (lokasi binary, service, hak file) dipisah dengan build tag.

Interval default 15 menit, bisa diubah.

## 6. Skema data

### Aturan normalisasi

- Field yang tidak dilaporkan bernilai `null` dan tampil sebagai "tidak tersedia". Nol berarti drive melaporkan nol.
- Satuan seragam: byte, derajat Celsius, jam, persen, UTC.
- NVMe `data_units_written` dikali 512.000 byte.
- Atribut ATA yang artinya bergantung vendor hanya dipakai bila ada di tabel pemetaan terverifikasi (model, sumber dokumentasi, satuan). Tabel kosong di awal.
- Counter yang turun, atau firmware yang berubah, dicatat sebagai kejadian dan memulai baseline tren baru.

### Metrik

| Metrik normal | NVMe (log health) | ATA/SATA (id atribut) |
|---|---|---|
| model, serial, firmware, kapasitas | identify | identify |
| temperature_c | temperature | temperatur dari smartctl (194/190) |
| power_on_hours | power_on_hours | 9 |
| power_cycles | power_cycles | 12 |
| bytes_written | data_units_written | 241, hanya bila terpetakan |
| bytes_read | data_units_read | 242, hanya bila terpetakan |
| percentage_used | percentage_used | atribut wear vendor, hanya bila terpetakan |
| available_spare_pct, spare_threshold_pct | available_spare, available_spare_threshold | tidak tersedia |
| media_errors | media_errors | tidak tersedia |
| error_log_entries | num_err_log_entries | tidak tersedia |
| critical_warning | critical_warning | tidak tersedia |
| unsafe_shutdowns | unsafe_shutdowns | tidak tersedia |
| reallocated_sectors | tidak tersedia | 5 |
| reported_uncorrect | tidak tersedia | 187 |
| pending_sectors | tidak tersedia | 197 |
| offline_uncorrectable | tidak tersedia | 198 |
| crc_errors | tidak tersedia | 199 |
| smart_passed | status SMART | status SMART |

Arti atribut ATA mengikuti konvensi umum, bukan standar yang mengikat vendor. Pemetaan diverifikasi terhadap output perangkat nyata sebelum rilis.

### Tabel SQLite

| Tabel | Isi utama |
|---|---|
| `devices` | id (UUID), model, serial, firmware, protokol, kapasitas, jenis (SSD/HDD), rating_tbw (input pengguna, boleh null), first_seen, last_seen |
| `snapshots` | device_id, taken_at, status baca, seluruh metrik normal (boleh null) |
| `ata_attributes` | snapshot_id, attr_id, nama, value, worst, thresh, raw |
| `raw_readings` | device_id, taken_at, JSON mentah terkompresi |
| `assessments` | device_id, taken_at, score (boleh null), status, confidence, reasons (JSON), ruleset_version |
| `alerts` | device_id, rule_id, severity, state, opened_at, resolved_at, last_notified_at |
| `deliveries` | alert_id, channel, hasil, percobaan |
| `database_identity` | ID acak database, agar klien notifikasi tahu bila database diganti |
| `schema_migrations` | versi yang sudah diterapkan |

Identitas drive: model + serial. Bila serial kosong, pakai WWN atau path, dan turunkan keyakinan.

JSON mentah disimpan sekali sehari dan setiap ada perubahan penting. Perkiraan kasar (belum diukur): ratusan MB per drive per tahun bila disimpan tiap 15 menit, jauh lebih kecil dengan aturan ini. MVP tidak menghapus data otomatis. Retensi ditambahkan di v1 sebagai opsi yang diaktifkan pengguna.

Migrasi: sebelum migrasi, database disalin dengan `VACUUM INTO` ke file berversi. Rollback berarti memulihkan salinan itu, dan jalur ini punya tes.

## 7. Health Score

Skor adalah aturan deterministik, bukan model machine learning. **Semua bobot di bawah adalah heuristik awal yang belum divalidasi terhadap data kegagalan.** `ruleset_version` disimpan pada setiap penilaian.

`score = min(100 - total penalti, batas atas terendah)`, dibulatkan, minimum 0.

### Batas atas (kondisi keras)

| Kondisi | Skor maksimum |
|---|---|
| SMART status gagal | 10 |
| NVMe critical_warning bit reliabilitas atau read-only | 15 |
| Atribut prefail ATA sedang di bawah ambang vendor | 20 |
| Spare NVMe di bawah ambang | 25 |

### Penalti

| Sinyal | Kondisi | Penalti |
|---|---|---|
| percentage_used | 80 sampai 99 | naik linear 0 sampai 25 |
| | 100 atau lebih | 35 |
| spare | selisih ke ambang 10 poin atau kurang | 20 |
| media_errors | lebih dari 0 | 10 |
| | bertambah dalam 7 hari | tambah 30 |
| reallocated_sectors | lebih dari 0 | 10 |
| | bertambah dalam 30 hari | tambah 20 |
| pending_sectors | lebih dari 0 | 20 |
| | bertambah dalam 7 hari | tambah 15 |
| offline_uncorrectable | lebih dari 0 | 20 |
| reported_uncorrect | lebih dari 0 | 10 |
| | bertambah dalam 30 hari | tambah 15 |
| crc_errors | bertambah dalam 7 hari | 5, pesan mengarah ke kabel atau koneksi |
| suhu | di atas ambang peringatan | 10 |
| | di atas ambang kritis | 25 |

Ambang suhu diambil dari drive bila dilaporkan. Bila tidak, default sementara: NVMe 70/80 °C, HDD 50/60 °C. Penilaian mencatat bahwa ambang default yang dipakai. Penalti suhu butuh tiga sampel berturut-turut.

Unsafe shutdown ditampilkan sebagai informasi, tanpa penalti.

### Status

| Skor | Status |
|---|---|
| 85 sampai 100 | Tidak ada tanda masalah |
| 65 sampai 84 | Perlu diperhatikan |
| 40 sampai 64 | Risiko meningkat, pastikan backup |
| 0 sampai 39 | Kritis, backup sekarang |
| null | Tidak bisa dinilai |

### Keyakinan

| Tingkat | Syarat |
|---|---|
| Tinggi | Histori 30 hari atau lebih dan metrik kunci lengkap |
| Sedang | Histori 7 sampai 29 hari, metrik kunci lengkap |
| Rendah | Histori di bawah 7 hari, atau ada metrik kunci yang hilang |

Metrik kunci NVMe: percentage_used, available_spare, media_errors, critical_warning. ATA: atribut 5, 197, 198. Bila semua metrik kunci hilang, skor `null`, meskipun status SMART lulus. Pengecualian: bila ada batas atas yang aktif (misalnya SMART gagal), skor tetap dihitung.

"Bertambah dalam N hari" berarti nilai terbaru lebih besar daripada sampel tertua dalam jendela N hari, dalam baseline yang sama.

Setiap penilaian menyertakan daftar alasan, misalnya: "Sektor pending bertambah 8 dalam 7 hari (penalti 35)".

### Perkiraan sisa umur

Yang diperkirakan adalah sisa keausan SSD, bukan waktu kegagalan.

- Cara utama: kemiringan Theil-Sen dari percentage_used terhadap waktu, menuju 100. Syarat: histori 30 hari atau lebih dan kenaikan 2 poin atau lebih.
- Cara kedua, bila pengguna mengisi rating TBW: (rating dikurangi total tertulis) dibagi laju tulis harian. Syarat: histori 30 hari atau lebih.
- Hasil tampil sebagai rentang. Di atas 5 tahun ditulis "lebih dari 5 tahun".
- Bila syarat tidak terpenuhi: "belum bisa diperkirakan" beserta alasannya.
- HDD: tidak ada perkiraan sisa umur.

## 8. Alerting

| Severity | Contoh pemicu |
|---|---|
| info | Drive baru terdeteksi, firmware berubah |
| warning | Skor turun ke bawah 65, sektor bertambah, suhu di atas ambang peringatan, drive tidak terbaca 3 kali berturut-turut |
| critical | Salah satu batas atas aktif, skor di bawah 40, suhu di atas ambang kritis |

- Kunci deduplikasi: `(device_id, rule_id)`. Hanya satu alert terbuka per kunci.
- Siklus: open, acknowledged, resolved.
- Notifikasi ulang hanya bila severity naik atau counter bertambah. Alert critical yang belum di-acknowledge diingatkan tiap 24 jam.
- Resolved setelah 3 sampel normal berturut-turut, agar tidak berkedip.
- Desktop: `sentinel.exe` (Windows) atau unit systemd pengguna (Linux) mengambil alert dari API. Bila belum ada sesi pengguna, alert menunggu.
- Webhook: POST JSON dengan tanda tangan HMAC. Email: SMTP dengan TLS. Keduanya nonaktif sampai pengguna mengisi.
- Pengiriman gagal dicoba ulang dengan backoff dan tercatat di `deliveries`.
- Rahasia disimpan terenkripsi DPAPI (Windows) atau file 0600 milik root (Linux). Tidak pernah dikembalikan lewat API.

## 9. Keamanan

- API hanya bind `127.0.0.1` (port default 47800, bisa diubah).
- Setiap permintaan data butuh token atau kunci sesi di header `Authorization`. Tanpa itu hanya file statis dashboard dan dua endpoint pembuka sesi (`POST /api/session/hello` dan `POST /api/session`) yang menjawab. Header `Host` dan `Origin` divalidasi.
- File token hanya terbaca Administrators dan pengguna pemasang (Windows), atau grup `sentinel` (Linux).
- Folder program hanya bisa ditulis admin.
- Tidak ada endpoint yang menjalankan perintah atau menerima path device.

## 10. UI

| Layar | Isi |
|---|---|
| Daftar drive | Nama, status, skor, keyakinan, suhu, terakhir dibaca |
| Detail drive | Skor dan alasan, perkiraan keausan, semua metrik, input rating TBW |
| Grafik historis | Suhu, data tertulis, keausan, counter error; rentang 24 jam, 7 hari, 30 hari, semua |
| Riwayat alert | Filter severity dan status, acknowledge |
| Pengaturan | Interval, webhook, email |

Setiap layar punya keadaan kosong, memuat, dan error. Semua bisa dipakai dengan keyboard. Arah visual (`DESIGN.md` atau arahan pengguna) ditetapkan sebelum UI dibangun. Aturan antislop diterapkan selama pengerjaan (keputusan penulis, pengguna belum menjawab).

Linux pada MVP membuka dashboard di browser lewat `sentinel open`, dan notifikasi dikirim oleh `sentinel notify` sebagai unit systemd pengguna. Di kedua OS, `sentinel` membaca file token dan memeriksa bahwa server memegang token yang sama, tanpa mengirim token itu. Lalu ia membuka dashboard dengan kode sekali pakai di fragment URL (`#code=`). Halaman menukar kode itu dengan kunci sesi, menghapusnya dari URL, menyimpan kuncinya di `sessionStorage`, dan mengirimnya lewat header `Authorization`. Cookie tidak dipakai, karena cookie ikut terkirim ke semua port di `127.0.0.1`. Tab baru perlu dibuka lagi lewat aplikasi atau `sentinel open`.

## 11. Struktur repo

```
optimus-sentinel/
  cmd/
    sentineld/          service
    sentinel/           aplikasi jendela, tray, notifikasi
  internal/
    collector/          interface, smartctl, fake
    normalize/          nvme.go, ata.go, vendor_map.go
    model/              tipe data bersama
    store/              sqlite, migrations/
    scoring/            aturan, tren, perkiraan keausan
    alert/              manager, channel
    api/                HTTP, auth
    platform/           windows/linux (service, path, rahasia)
  web/                  React + Vite, hasil build di-embed ke sentineld
  packaging/
    windows/            skrip Inno Setup
    linux/              unit systemd
  testdata/smartctl/    fixture JSON, serial dianonimkan
  docs/
```

## 12. Build dan testing

Perintah target (belum dijalankan, toolchain belum terpasang):

```
go test ./...
go build -o dist/sentineld.exe ./cmd/sentineld
go build -ldflags "-H windowsgui" -o dist/sentinel.exe ./cmd/sentinel
npm --prefix web ci
npm --prefix web run build
iscc packaging/windows/setup.iss
```

Build web harus selesai sebelum build `sentineld`, karena hasilnya di-embed.

| Lapisan | Cara uji |
|---|---|
| Normalizer | Fixture JSON, termasuk field hilang dan nilai aneh |
| Scoring | Tes berbasis tabel untuk tiap aturan, batas, dan keyakinan |
| Alert | Jam palsu: deduplikasi, eskalasi, resolve |
| Store | Migrasi naik dan pemulihan dari salinan |
| Collector | smartctl palsu: timeout, exit code bitmask, JSON rusak |
| API | Token, Host, Origin |
| Hardware | Uji manual read-only di drive nyata, Windows dan Linux |

Fixture sintetis diberi label sintetis. Mesin virtual biasanya tidak meneruskan SMART asli, jadi uji Linux butuh mesin fisik.

## 13. Rencana rilis

### MVP

Isi: collector Windows dan Linux, NVMe dan SATA, SQLite, scoring, alert desktop dan webhook, daftar dan detail drive, grafik, riwayat alert, installer `.exe`, unit systemd. smartmontools dipasang terpisah.

Selesai bila:

- Semua tes lolos.
- Di minimal satu NVMe dan satu SATA nyata, nilai tampil cocok dengan output smartctl.
- Berjalan 7 hari tanpa crash dan tanpa alert duplikat.
- Install dan uninstall bersih; data tetap ada kecuali pengguna memilih menghapus.

### v1

Isi: email, retensi opsional, paket `.deb`, bundling smartctl (setelah cek lisensi GPL), pemetaan vendor terverifikasi pertama, code signing, ekspor laporan.

Selesai bila:

- Pengguna non-teknis bisa memasang tanpa bantuan.
- Upgrade dari MVP mempertahankan histori.
- Diuji pada daftar drive dan enclosure yang dipublikasikan.

### v2

Isi: macOS, sinkronisasi SaaS opt-in (antrean outbox), dashboard armada untuk tim IT, evaluasi ulang bobot skor dengan data lapangan.

Selesai bila:

- Sinkronisasi mati secara default dan data yang dikirim bisa diperiksa pengguna.
- macOS lolos kriteria MVP.

Persiapan SaaS sejak MVP: ID UUID, waktu UTC, `ruleset_version`, dan payload webhook berversi.

## 14. Risiko

| Risiko | Mitigasi |
|---|---|
| Positif palsu merusak kepercayaan | Alasan terbuka, keyakinan, syarat sampel berturut-turut |
| Negatif palsu: drive mati mendadak | Status tidak pernah berbunyi "aman", UI menyarankan backup |
| Bobot skor keliru | Versi aturan, penilaian bisa dihitung ulang dari histori |
| Variasi atribut antar vendor | Tabel pemetaan terverifikasi, selain itu "tidak tersedia" |
| Drive tidak terbaca (USB, RAID) | Ditampilkan jelas sebagai tidak terbaca |
| Proses privileged diserang | Bagian 9, permukaan API kecil |
| Lisensi smartmontools | Tidak dibundel sebelum dicek |
| SmartScreen memblokir `.exe` | Code signing di v1 |
| Database rusak | WAL, salinan sebelum migrasi |

## 15. Diserahkan ke pembangun

Pustaka tray dan WebView2, router HTTP, struktur komponen React, format log, dan nama internal. Syaratnya: tanpa cgo untuk `sentineld`, dan lisensi dependensi permisif.

## 16. Langkah minggu ini

Tiga langkah pertama mengubah sistem atau folder, jadi masing-masing butuh izin pengguna.

1. Pasang Go dan smartmontools.
2. `git init` di folder proyek.
3. Ambil fixture dari drive nyata (perintah baca saja, butuh admin).
4. Tulis rencana implementasi, lalu kerjakan: model data, normalizer, scoring, collector, store, alert, API, UI.
