# Optimus Sentinel

Pemantau kesehatan SSD dan HDD. Program membaca data SMART lewat `smartctl`, menyimpan histori di SQLite, lalu memberi skor beserta alasan dan tingkat keyakinannya. Program hanya membaca: tidak ada perintah yang mengubah drive.

Yang tersedia sekarang adalah perintah sekali jalan `sentineld once`. Service, jendela aplikasi, dan installer belum dibuat.

## Status pengujian

- **Belum ada yang diuji di hardware nyata.** Semua tes memakai data sintetis dan collector palsu. Nilai yang tampil belum pernah dibandingkan dengan keluaran `smartctl` dari drive sungguhan.
- Versi Linux baru dikompilasi silang dari Windows. Binary-nya belum pernah dijalankan.
- Bobot skor adalah heuristik awal yang belum divalidasi dengan data kegagalan drive.

## Kebutuhan

- Go sesuai versi di `go.mod`, untuk build.
- smartmontools, dipasang terpisah. Program ini tidak membawa atau memasangnya.
- Hak Administrator (Windows) atau root (Linux), karena akses SMART umumnya membutuhkannya.

`smartctl` ikut berjalan dengan hak admin. Karena itu file dan foldernya sebaiknya hanya bisa ditulis oleh admin. Program meminta path absolut dan tidak mencari di `PATH`, tetapi tidak memeriksa izin filenya.

## Build

Windows:

```
go test ./...
go build -o dist/sentineld.exe ./cmd/sentineld
```

Linux, dari Git Bash atau shell Linux:

```
GOOS=linux CGO_ENABLED=0 go build -o dist/sentineld ./cmd/sentineld
```

## Pemakaian

Di terminal Administrator (sesuaikan path `smartctl` dengan lokasi pemasangan):

```
dist\sentineld.exe once --db C:\ProgramData\OptimusSentinel\sentinel.db --smartctl "C:\Program Files\smartmontools\bin\smartctl.exe"
```

| Opsi | Arti |
|---|---|
| `--db` | File database. Foldernya dibuat bila belum ada. Wajib. |
| `--smartctl` | Path absolut ke `smartctl`. Wajib. |
| `--webhook` | URL tujuan alert. Opsional; tanpa opsi ini tidak ada data yang dikirim keluar. |

Untuk tiap drive, program menampilkan model, hasil pembacaan, status, skor atau "tidak tersedia", keyakinan, dan alasan. Tren baru terbaca bila perintah dijalankan berkala dengan database yang sama.

| Kode keluar | Arti |
|---|---|
| 0 | Semua drive terbaca atau sedang standby |
| 1 | Proses gagal, tidak ada drive yang ditemukan, ada drive yang bermasalah saat dibaca atau disimpan, atau alert tidak terkirim |
| 2 | Opsi salah, termasuk URL webhook yang tidak valid; tidak ada drive yang dibaca |

Skor rendah tidak mengubah kode keluar. Drive standby yang belum pernah terbaca dilaporkan sebagai kesalahan, karena belum ada datanya.

### Webhook

Rahasia untuk tanda tangan HMAC dibaca dari variabel `SENTINEL_WEBHOOK_SECRET`. Tanpa rahasia itu, `--webhook` ditolak. URL harus `https`, kecuali untuk `localhost` dan `127.0.0.1`. Yang dikirim adalah isi alert serta ID, model, dan nomor seri drive.

Alert dikirim satu per satu, mulai dari yang paling berat, setelah semua drive selesai dan hasilnya tampil. Bila server gagal menjawab, percobaan ulang bisa memakan sekitar 36 menit per alert. Ctrl+C menghentikannya.

## Batasan

- Skor tinggi bukan jaminan. Drive bisa mati tanpa tanda di SMART, jadi backup tetap perlu.
- Data yang tidak dilaporkan drive tampil sebagai "tidak tersedia" dan tidak diganti angka perkiraan.
- Sebagian enclosure USB dan mode RAID menyembunyikan SMART.
- HDD yang sedang standby dilewati agar tidak terbangun.
- Drive yang hilang dari pemindaian dihitung gagal dibaca selama 7 hari sejak terakhir terbaca. Ini juga berlaku untuk drive USB yang sengaja dicabut.
- Dua drive dengan model dan nomor seri sama dibedakan lewat WWN, atau lewat path bila WWN tidak ada. Pada kasus kedua, perubahan path dapat memulai histori baru.
- Alert yang gagal terkirim tetap tersimpan di database, tetapi pengirimannya tidak diulang pada proses berikutnya. Pengecualiannya alert kritis yang masih terbuka, yang diingatkan lagi setelah 24 jam.
- Database tidak pernah dibersihkan otomatis.
