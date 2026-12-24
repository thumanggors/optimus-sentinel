# Optimus Sentinel

Pemantau kesehatan SSD dan HDD. Program membaca data SMART lewat `smartctl`, menyimpan histori di SQLite, lalu memberi skor beserta alasan dan tingkat keyakinannya. Program hanya membaca: tidak ada perintah yang mengubah drive.

Yang tersedia sekarang adalah perintah sekali jalan `sentineld once` dan pemantauan terus-menerus `sentineld run`. Pemasangan sebagai service, jendela aplikasi, dan installer belum dibuat.

## Status pengujian

- Diuji satu kali pada 2026-12-24 di Windows 11 dengan smartmontools 7.5: satu NVMe internal (Intel) dan satu NVMe lewat USB (bridge Realtek). Keduanya terbaca, dan nilai utama di database cocok dengan keluaran `smartctl`.
- **Belum diuji di hardware:** SATA SSD, HDD, standby, drive yang rusak, RAID, pemakaian berhari-hari, dan webhook ke server sungguhan.
- `sentineld run` baru diuji lewat tes otomatis dengan drive palsu, belum dengan `smartctl` sungguhan atau sebagai service.
- Versi Linux baru dikompilasi silang dari Windows. Binary-nya belum pernah dijalankan.
- Perintah izin folder di bagian [Folder database](#folder-database) ditulis dari dokumentasi `icacls` dan belum dijalankan.
- Bobot skor adalah heuristik awal yang belum divalidasi dengan data kegagalan drive.

## Kebutuhan

- Go sesuai versi di `go.mod`, untuk build.
- smartmontools, dipasang terpisah. Program ini tidak membawa atau memasangnya.
- Hak Administrator (Windows) atau root (Linux), karena akses SMART umumnya membutuhkannya.

`smartctl` ikut berjalan dengan hak admin. Karena itu file dan foldernya sebaiknya hanya bisa ditulis oleh admin. Program meminta path absolut dan tidak mencari di `PATH`. `run` menolak `smartctl` yang bisa diubah pengguna biasa, sedangkan `once` tidak memeriksa izin filenya.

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

## Folder database

Di Windows, pengguna biasa boleh membuat file dan folder di dalam `C:\ProgramData`. Folder yang dibuat di sana mewarisi izin itu. Tanpa langkah di bawah, pengguna biasa bisa menaruh file di folder database, atau membuat foldernya lebih dulu dan memilikinya. Akibatnya histori bisa dipalsukan, alert bisa disembunyikan, atau program yang berjalan sebagai SYSTEM bisa diarahkan menulis ke tempat lain.

Buat folder itu sekali, sebelum pemakaian pertama, di terminal Administrator:

```
mkdir "C:\ProgramData\OptimusSentinel"
icacls "C:\ProgramData\OptimusSentinel" /setowner "*S-1-5-32-544"
icacls "C:\ProgramData\OptimusSentinel" /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F"
```

`S-1-5-18` adalah SYSTEM dan `S-1-5-32-544` adalah grup Administrators. SID dipakai karena nama grup berbeda di Windows berbahasa lain.

Perintah `/setowner` harus melaporkan berhasil, tanpa file yang gagal diproses. Bila gagal, jangan pakai folder itu: pemilik folder tetap bisa mengubah izinnya.

Bila `mkdir` melaporkan foldernya sudah ada, jangan lanjutkan: orang lain mungkin yang membuatnya. Periksa isinya, lalu pakai nama folder lain atau hapus folder itu dan ulangi.

Setelah itu periksa hasilnya:

```
icacls "C:\ProgramData\OptimusSentinel"
dir /a "C:\ProgramData\OptimusSentinel"
```

Perintah pertama harus menampilkan hanya dua entri, untuk SYSTEM dan Administrators, dan tidak ada yang bertanda `(I)`. Perintah kedua (untuk Command Prompt; di PowerShell pakai `Get-ChildItem -Force`) harus menampilkan folder kosong.

**Batasan:** `run` membuat folder yang belum ada dengan izin yang benar dan menolak folder yang bisa diubah pengguna biasa. `once` membuat folder yang belum ada, tetapi tidak mengatur atau memeriksa izinnya, dan tidak memperingatkan bila foldernya bisa ditulis pengguna biasa.

## Pemakaian

Siapkan dulu [folder database](#folder-database). Di terminal Administrator (sesuaikan path `smartctl` dengan lokasi pemasangan):

```
dist\sentineld.exe once --db C:\ProgramData\OptimusSentinel\once.db --smartctl "C:\Program Files\smartmontools\bin\smartctl.exe"
```

| Opsi | Arti |
|---|---|
| `--db` | File database. Foldernya dibuat bila belum ada, tanpa mengatur izinnya. Wajib. |
| `--smartctl` | Path absolut ke `smartctl`. Wajib. |
| `--webhook` | URL tujuan alert. Opsional; tanpa opsi ini tidak ada data yang dikirim keluar. |

Untuk tiap drive, program menampilkan model, hasil pembacaan, status, skor atau "tidak tersedia", keyakinan, alasan, dan perkiraan sisa keausan SSD atau sebab perkiraan itu belum ada. Tren baru terbaca bila perintah dijalankan berkala dengan database yang sama.

| Kode keluar | Arti |
|---|---|
| 0 | Semua drive terbaca atau sedang standby |
| 1 | Proses gagal, tidak ada drive yang ditemukan, ada drive yang bermasalah saat dibaca atau disimpan, atau alert tidak terkirim |
| 2 | Opsi salah, termasuk URL webhook yang tidak valid; tidak ada drive yang dibaca |

Bila database tidak bisa dibuka, drive tetap dibaca dan dinilai dari pembacaan saat itu saja, alert kritis tetap dikirim, dan kode keluarnya 1.

Skor rendah tidak mengubah kode keluar. Drive standby yang belum pernah terbaca dilaporkan sebagai kesalahan, karena belum ada datanya.

Jangan jalankan `once` pada database milik service yang sedang berjalan (`sentinel.db` di folder datanya). Keduanya tidak saling menunggu, sehingga alert yang baru ditandai sudah dilihat bisa terbuka lagi dan diingatkan ulang. Pakai file database lain, seperti pada contoh di atas.

### Pemantauan terus-menerus

```
dist\sentineld.exe run
```

Drive dibaca segera setelah mulai, lalu tiap interval (bawaan 15 menit), sampai dihentikan dengan Ctrl+C. Tanpa `--data <folder>`, folder datanya `C:\ProgramData\OptimusSentinel` di Windows dan `/var/lib/optimus-sentinel` di Linux. Isinya:

| File | Isi |
|---|---|
| `config.json` | Pengaturan, bila sudah pernah disimpan. Perubahan `smartctl` dan `port` berlaku setelah dijalankan ulang; interval dan webhook yang diubah lewat API berlaku langsung. |
| `sentinel.db` | Histori drive, alert, dan antrean pengiriman |
| `api.token` | Token untuk API di `127.0.0.1`, port bawaan 47800 |
| `sentineld.log` | Log. Setelah 5 MB diganti namanya menjadi `sentineld.log.1`, yang menimpa file lama. |

Program berhenti dengan kode keluar 1 bila folder data atau `smartctl` bisa diubah pengguna biasa, `config.json` rusak (file itu tidak ditimpa), atau database tidak bisa dibuka. Selama berhenti, tidak ada drive yang dipantau.

Bila port sudah dipakai atau `api.token` bermasalah, drive tetap dipantau dan webhook tetap dikirim. API dicoba lagi tiap 30 detik, dan sebabnya tercatat di log.

Di Windows, rahasia webhook hanya bisa dibuka oleh akun yang menyimpannya. Bila `run` dijalankan dengan akun lain, alert tetap masuk antrean dan log menyebut bahwa URL serta rahasianya perlu diisi ulang.

### Webhook

Bagian ini untuk `once`. Pada `run`, webhook diatur lewat API dengan rahasia 16 sampai 512 byte, dan alert yang gagal terkirim dicoba lagi sampai 7 hari.

Rahasia untuk tanda tangan HMAC dibaca dari variabel `SENTINEL_WEBHOOK_SECRET`. Tanpa rahasia itu, `--webhook` ditolak. URL harus `https`, kecuali untuk `localhost` dan `127.0.0.1`. Yang dikirim adalah isi alert serta ID, model, dan nomor seri drive.

Alert dikirim satu per satu, mulai dari yang paling berat, setelah semua drive selesai dan hasilnya tampil. Bila server gagal menjawab, percobaan ulang bisa memakan sekitar 36 menit per alert. Ctrl+C menghentikannya.

## Batasan

- Skor tinggi bukan jaminan. Drive bisa mati tanpa tanda di SMART, jadi backup tetap perlu.
- Data yang tidak dilaporkan drive tampil sebagai "tidak tersedia" dan tidak diganti angka perkiraan.
- Sebagian enclosure USB dan mode RAID menyembunyikan SMART.
- HDD yang sedang standby dilewati agar tidak terbangun.
- Bila drive berhenti melaporkan suatu data, nilai terakhirnya tetap dipakai dalam penilaian dan alasannya diberi keterangan. Alert terkait tidak dianggap selesai sampai drive melaporkan data itu lagi dan nilainya normal.
- Drive yang tadinya melaporkan metrik kunci lalu tidak lagi melaporkan satu pun dihitung gagal dibaca.
- Atribut prefail ATA yang gagal tetap dihitung gagal sampai satu pembacaan memuat semua atribut yang pernah gagal itu dalam keadaan sehat. Bila drive tidak pernah melaporkan barisnya lagi, alert itu tetap terbuka. Ini tidak berlaku untuk kegagalan yang hanya tercatat di database versi lama, karena ID atributnya belum disimpan.
- Bila `smartctl` menyebut nama device yang sama lebih dari sekali, hanya yang pertama dibaca dan sebuah peringatan ditampilkan.
- Selama database tidak bisa ditulis, alert kritis yang belum tersimpan dikirim lagi pada setiap proses. Tanpa database, tren, suhu, dan drive yang hilang tidak bisa dinilai.
- Drive yang hilang dari pemindaian dihitung gagal dibaca sampai alert-nya muncul (3 kali berturut-turut), lalu tetap ditampilkan sampai 7 hari sejak terakhir terlihat. Ini juga berlaku untuk drive USB yang sengaja dicabut.
- Dua drive dengan model dan nomor seri sama dibedakan lewat WWN, atau lewat path bila WWN tidak ada. Pada kasus kedua, perubahan path dapat memulai histori baru.
- Pada `once`, alert yang gagal terkirim tetap tersimpan di database, tetapi pengirimannya tidak diulang pada proses berikutnya. Pengecualiannya alert kritis yang masih terbuka, yang diingatkan lagi setelah 24 jam.
- Database tidak pernah dibersihkan otomatis.
