# Optimus Sentinel

Pemantau kesehatan SSD dan HDD. Program membaca data SMART lewat `smartctl`, menyimpan histori di SQLite, lalu memberi skor beserta alasan dan tingkat keyakinannya. Program hanya membaca: tidak ada perintah yang mengubah drive.

Yang tersedia sekarang adalah perintah sekali jalan `sentineld once`, pemantauan terus-menerus `sentineld run`, pemasangan sebagai service, aplikasi desktop untuk Windows, installer untuk Windows, serta `sentinel open` dan `sentinel notify` untuk pengguna Linux.

## Status pengujian

- Pembacaan drive diuji pada 2026-12-24 dan 2026-12-25 di satu komputer Windows 11 (build 26300) dengan smartmontools 7.5: satu NVMe internal (Intel) dan satu NVMe lewat USB (bridge Realtek). Pada kedua NVMe itu nilai yang ditampilkan sama dengan keluaran `smartctl`, kecuali yang berubah di antara dua waktu pembacaan.
- **Belum diuji di hardware:** SATA SSD, HDD, standby, drive yang rusak, RAID, dan pemakaian berhari-hari. Uji jalan 7 hari dengan 0.1.2 dimulai pada 2026-12-25 pukul 23.44 dan belum selesai.
- Service Windows diuji satu kali pada 2026-12-24 di komputer yang sama. `install` membuat folder data dengan izin yang benar, service membaca kedua NVMe lewat `smartctl` dan menjawab di API, lalu mulai sendiri setelah Windows di-restart dengan pengaturan webhook yang masih terbaca. Sesudahnya drive dibaca tiap 15 menit selama sekitar satu setengah jam. `uninstall` menghapus service dan membiarkan folder data, dan pemasangan ulang dengan `--use-existing-data` melanjutkan histori yang sama.
- Pada 2026-12-25, dengan service sungguhan: setelah prosesnya dimatikan paksa, Windows memulainya lagi sesudah 61 detik. `config.json` yang rusak ditolak, sebabnya tercatat di Event Viewer, dan file itu tidak diubah.
- Webhook baru diuji ke penerima di komputer yang sama: tanda tangannya cocok, dan alert dikirim ulang setelah penerima yang tadinya mati hidup lagi. **Belum diuji:** webhook ke server sungguhan.
- Aplikasi desktop Windows diuji pada 2026-12-25 di komputer yang sama, dengan data contoh dan dengan service sungguhan: jendela, tombol Tab, halaman saat service mati, ikon, menu termasuk "Keluar", dan notifikasi dengan teks lengkap. Dengan 0.1.2, ikon kembali setelah Explorer dimulai ulang. Setelah Windows di-restart, service dan ikon mulai sendiri, tidak ada jendela yang terbuka sendiri, dan notifikasi lama tidak terulang. **Belum diuji:** logoff, skala tampilan selain 100%, layar dengan skala berbeda, komputer tanpa WebView2 Runtime, dan pembaca layar.
- Mode Jangan Ganggu diuji pada hari dan komputer yang sama. Mode itu menahan alert peringatan, dan alert kritis tampil setelah pengguna mengizinkan notifikasi penting di Settings. Dengan versi 0.1.1, klik alert kritis membuka jendela di depan: dari layar, dari daftar notifikasi, dan setelah "Keluar". Dengan 0.1.2, klik peringatan juga membuka jendela, dari layar dan dari daftar, dan tiap klik memulai program satu kali. Peringatan itu dikirim program uji yang memakai kode notifikasi yang sama, bukan alert dari service. **Belum diuji:** versi Windows lain.
- Installer Windows diuji pada 2026-12-25 di komputer yang sama: empat kali memperbarui service yang sedang berjalan, terakhir ke 0.1.2, lalu penghapusan beserta datanya, dan pemasangan ulang dengan folder data yang dikembalikan. Histori, alert, dan pengaturan tetap ada pada setiap pembaruan. Penghapus 0.1.2 menawarkan "Simpan histori dan pengaturan" sebagai pilihan awal. Setelah dihapus dengan pilihan itu dan dipasang lagi, semua pembacaan, alert, dan pengaturan masih ada. **Belum diuji:** penghapusan data dengan 0.1.2, pemulihan bila pemasangan gagal, dan peringatan SmartScreen.
- **Diubah setelah 0.1.1 dan belum diuji di komputer sungguhan:** pesan "Pemantauan drive tidak terhubung" sebagai notifikasi yang bisa diklik, satu notifikasi untuk tiap alert beserta waktu alert lama, notifikasi segera setelah ikon siap, tombol "Coba lagi" yang ditekan sangat cepat, serta teks webhook, riwayat alert, dan peringatan suhu NVMe.
- Unit systemd di `packaging/linux` dan langkah pemasangan Linux belum pernah dijalankan.
- Versi Linux baru dikompilasi silang dari Windows. Binary-nya belum pernah dijalankan, termasuk `sentinel open`, `sentinel notify`, dan unit `sentinel-notify.service`. Aturan notifikasinya diuji di Windows dengan data dan jam tiruan, tanpa `notify-send` sungguhan.
- Bobot skor adalah heuristik awal yang belum divalidasi dengan data kegagalan drive.

## Kebutuhan

- Go sesuai versi di `go.mod`, untuk build.
- Node.js 24, hanya untuk build dashboard.
- Inno Setup 7, hanya untuk membuat installer Windows.
- smartmontools, dipasang terpisah. Program ini tidak membawa atau memasangnya.
- Hak Administrator (Windows) atau root (Linux), karena akses SMART umumnya membutuhkannya.

`smartctl` ikut berjalan dengan hak admin. Karena itu file dan foldernya sebaiknya hanya bisa ditulis oleh admin. Program meminta path absolut dan tidak mencari di `PATH`. `run` menolak `smartctl` yang bisa diubah pengguna biasa, sedangkan `once` tidak memeriksa izin filenya.

## Build

Dashboard dibuat lebih dulu, karena ikut disertakan ke dalam program. Tanpa langkah ini program tetap bisa di-build, tetapi `/` menjawab bahwa dashboard belum disertakan.

```
npm --prefix web ci
npm --prefix web run build
```

Windows:

```
go test ./...
go build -o dist/sentineld.exe ./cmd/sentineld
go build -ldflags "-H windowsgui" -o dist/sentinel.exe ./cmd/sentinel
```

`sentinel.exe` hanya untuk Windows x64. `-H windowsgui` mencegah jendela konsol ikut terbuka. Ikon, manifest, dan informasi versinya sudah ada di `cmd/sentinel/rsrc_windows_amd64.syso`. Setelah mengubah sumbernya di `cmd/sentinel/winres`, buat ulang dengan:

```
node cmd/sentinel/winres/render.mjs
go run github.com/tc-hib/go-winres@v0.3.3 make --in cmd/sentinel/winres/winres.json --out cmd/sentinel/rsrc --arch amd64
```

### Installer Windows

Satu perintah menjalankan semua tes, membuat dashboard dan kedua program, lalu membungkusnya:

```
powershell -ExecutionPolicy Bypass -File packaging\windows\build.ps1 -Version 0.1.2
```

Hasilnya `dist\OptimusSentinel-Setup-0.1.2.exe`, dan SHA-256 file itu ditampilkan di akhir. Script berhenti pada kegagalan pertama. Installer hanya dibuat, tidak dijalankan. Inno Setup 7 dicari di folder pemasangan pengguna ini dan di `Program Files`; untuk lokasi lain tambahkan `-Iscc "<path ISCC.exe>"`. Versinya masuk ke kedua program (`sentineld --version`), ke informasi file `sentinel.exe`, dan ke installer.

### Linux

Dari Git Bash atau shell Linux:

```
GOOS=linux CGO_ENABLED=0 go build -o dist/sentineld ./cmd/sentineld
GOOS=linux CGO_ENABLED=0 go build -o dist/sentinel ./cmd/sentinel
```

### Mencoba dan menguji

Untuk mencoba dashboard dengan data contoh, tanpa service dan tanpa membaca drive:

```
go run ./internal/devserver
```

Perintah itu menampilkan URL untuk dibuka di browser. Datanya disimpan di folder sementara, yang dihapus saat dihentikan dengan `q` lalu Enter, atau Ctrl+C. `--empty` memulai tanpa drive, `--port` memilih port.

Untuk mencoba aplikasi desktop dengan data yang sama, jalankan `go run ./internal/devserver --port 47821`, lalu dari PowerShell lain, dengan folder yang ditampilkan devserver di baris `Folder:`:

```
$env:LOCALAPPDATA = "$env:TEMP\sentinel-coba"
dist\sentinel.exe --port 47821 --data "<folder dari devserver>"
```

Baris pertama membuat catatan notifikasi dan data WebView2 percobaan terpisah dari yang asli. Tutup dulu jendela dan ikon Optimus Sentinel yang sudah berjalan, karena hanya ada satu untuk tiap sesi pengguna.

Tes dashboard:

```
npm --prefix web test
npm --prefix web run e2e
```

`e2e` membuat build sendiri, menjalankan devserver di port bebas, dan memakai Microsoft Edge yang sudah terpasang.

## Folder data

`install` dan `run` membuat folder datanya sendiri, jadi izinnya tidak perlu diatur dengan tangan. Di Windows foldernya `C:\ProgramData\OptimusSentinel`, dan izin untuk SYSTEM dan Administrators saja dipasang pada saat folder dibuat. Pengguna biasa tidak bisa menaruh atau mengubah file di sana.

Bila foldernya sudah ada, isi dan izinnya hanya diperiksa, tidak diubah:

- Folder atau isi yang bisa diubah pengguna biasa ditolak, begitu juga symlink dan junction. Pengguna biasa boleh membuat folder di `C:\ProgramData`, jadi folder seperti itu bisa saja disiapkan orang lain.
- `install` juga menolak folder yang sudah berisi, karena izin yang benar tidak membuktikan siapa yang membuat isinya. Periksa isinya dulu. Bila memang dari pemasangan sebelumnya, ulangi dengan `--use-existing-data`.

`once` tidak mengatur atau memeriksa izin folder `--db`. Pilih folder yang hanya bisa ditulis admin, seperti pada contoh di bawah. Jangan memakai `C:\ProgramData\OptimusSentinel` sebelum service terpasang: folder yang dibuat `once` di sana mewarisi izin yang longgar, dan `install` akan menolaknya.

## Pasang dengan installer (Windows)

Installer ini baru diuji di satu komputer, lihat [Status pengujian](#status-pengujian).

1. Pasang [smartmontools](https://www.smartmontools.org) di lokasi bawaannya. Installer berhenti bila `C:\Program Files\smartmontools\bin\smartctl.exe` tidak ada.
2. Installer tidak ditandatangani, jadi Windows SmartScreen akan memperingatkan bahwa penerbitnya tidak dikenal. Sebelum melanjutkan, bandingkan SHA-256 file itu dengan yang ditampilkan `build.ps1`:

   ```
   Get-FileHash .\OptimusSentinel-Setup-0.1.2.exe
   ```

   Bila sama, pilih "More info" lalu "Run anyway". Bila berbeda, jangan jalankan.
3. Jalankan dengan masuk sebagai pengguna yang akan memakai aplikasinya. Pengguna yang login di desktop itulah yang mendapat izin membaca token API, juga bila Windows meminta kata sandi akun admin lain.

Program dipasang ke `C:\Program Files\OptimusSentinel`, dan lokasinya tidak bisa diganti. Installer memasang dan memulai service, membuat pintasan di Start Menu, dan memulai ikon notifikasi saat pengguna mana pun login. Ikon itu tidak muncul untuk akun yang tidak bisa membaca token.

Bila folder data sudah ada tetapi service tidak terpasang, installer bertanya apakah data itu dipakai. Pilih Ya bila Optimus Sentinel pernah dipasang di komputer ini, juga bila pemasangan sebelumnya gagal atau terhenti: histori dan pengaturan lalu tetap dipakai. Bila Tidak, pemasangan dibatalkan dan tidak ada yang diubah. Pindahkan folder itu hanya bila datanya memang tidak diinginkan.

### Memperbarui

Jalankan installer versi baru. Pemasangan dengan tangan di folder yang sama juga diperbarui dengan cara ini. Histori, pengaturan, dan token tetap dipakai, sedangkan izin membaca token pindah ke pengguna yang sedang login. Service lama tetap berjalan sampai semua file baru sudah disalin dan diperiksa. Sesudah itu aplikasi ditutup di semua sesi pengguna, dan service diganti; selama penggantian drive tidak dipantau.

Bila penggantian gagal, installer mencoba memasang kembali versi lama, lalu menyebutkan apakah drive masih dipantau dan apakah histori bisa dipakai. Bila Windows belum selesai menghapus service lama, installer meminta Anda menutup jendela Services dan Task Manager. Bila installer terhenti di tengah penggantian, misalnya karena listrik padam, jalankan installer lagi dan jawab Ya untuk pertanyaan data lama. Sebelum versi baru mengubah susunan database, salinannya disimpan sebagai `sentinel.db.bak-v...` di folder data. Versi lama tidak bisa membuka database yang sudah diubah. Bila versi lama terpaksa dipasang kembali sesudah itu, ia memantau tanpa histori, dashboard, dan notifikasi desktop. Histori tidak hilang: jalankan lagi installer versi baru, dan versi baru membuka database yang sama. Installer tidak mengembalikan salinan itu sendiri.

### Tanpa pertanyaan

Dengan `/VERYSILENT /SUPPRESSMSGBOXES`, installer tidak menampilkan apa pun dan aplikasi tidak dibuka. Pembaruan mempertahankan data. Bila folder data ada tetapi service tidak, pemasangan berhenti. Setelah pembaruan, ikon notifikasi baru muncul lagi saat login berikutnya atau saat aplikasi dibuka.

| Kode keluar | Arti |
|---|---|
| 0 | Terpasang, service berjalan, dan database dipakai |
| 1 | smartmontools belum terpasang, atau installer tidak bisa dimulai |
| 7 | Dihentikan sebelum ada yang diubah, misalnya karena tidak ada pengguna yang login di desktop |
| 10 | Service versi baru tidak bisa dipasang. Log installer di `%TEMP%` menyebut sebabnya dan keadaan service |
| 11 | Terpasang dan drive dipantau, tetapi service tidak bisa memakai database. Sebabnya ada di log installer dan di `sentineld.log` |
| Lainnya | Pemasangan gagal, lihat [daftar Inno Setup](https://jrsoftware.org/ishelp/topic_setupexitcodes.htm) |

### Menghapus

Hapus "Optimus Sentinel" lewat Settings, Apps. Aplikasi ditutup dan service dihapus, lalu ada dua pilihan: "Simpan histori dan pengaturan" atau "Hapus permanen". Hanya "Hapus permanen" yang menghapus folder `C:\ProgramData\OptimusSentinel`, dan itu tidak bisa dibatalkan. Bila penghapusan dijalankan dengan `/SILENT` atau `/VERYSILENT`, pertanyaan itu tidak muncul dan folder tetap ada. Folder itu juga dibiarkan bila isinya bisa diubah pengguna biasa atau memuat symlink atau junction, atau bila Windows belum selesai menghapus service.

Yang tidak pernah dihapus adalah `%LOCALAPPDATA%\OptimusSentinel` milik tiap pengguna, yang berisi catatan notifikasi dan berkas kerja jendela.

## Pasang sebagai service dengan tangan (Windows)

Untuk pemakaian biasa, pakai [installer](#pasang-dengan-installer-windows).

Semua perintah di bagian ini untuk PowerShell yang dibuka sebagai Administrator.

Bagian ini baru diuji di satu komputer, lihat [Status pengujian](#status-pengujian).

1. Pasang smartmontools.
2. Salin program ke folder yang hanya bisa ditulis admin. Service berjalan sebagai SYSTEM, jadi `install` menolak program atau `smartctl` yang bisa diubah pengguna biasa. Dari folder proyek:

   ```
   mkdir "C:\Program Files\OptimusSentinel"
   copy dist\sentineld.exe "C:\Program Files\OptimusSentinel\"
   ```

3. Pasang dan mulai service. `--user` adalah akun yang boleh membaca token API; nama akun yang sedang dipakai bisa dilihat dengan `whoami`.

   ```
   & "C:\Program Files\OptimusSentinel\sentineld.exe" install --user "NAMA-PC\nama"
   ```

   `--session-user` sebagai pengganti `--user` memilih akun yang sedang login di desktop.

   Setelah berhasil, program menampilkan nama lengkap akun yang diberi izin. Pastikan itu akun yang dimaksud.

   Tambahkan `--smartctl "<path absolut>"` bila `smartctl` tidak ada di `C:\Program Files\smartmontools\bin`.

Service bernama `OptimusSentinel`, mulai bersama Windows, dan dimulai lagi setelah 60 detik bila gagal.

Periksa:

```
sc.exe query OptimusSentinel
```

Kesalahan saat service mulai atau berhenti dicatat di Event Viewer, bagian Windows Logs, Application, dengan sumber `OptimusSentinel`. Yang terjadi selama pemantauan dicatat di `sentineld.log` di folder data, yang hanya bisa dibaca admin.

Hapus:

```
& "C:\Program Files\OptimusSentinel\sentineld.exe" uninstall
```

Service dihentikan dan dihapus. Folder data tidak disentuh; hapus sendiri bila historinya tidak diperlukan lagi.

### Mengganti akun `--user`

Memasang ulang dengan `--user` lain memindahkan izin baca `api.token`, tetapi isi tokennya tetap sama. Akun lama yang pernah membaca token itu masih bisa memakai API. Untuk benar-benar mencabut aksesnya, hapus `api.token` di antara `uninstall` dan `install`, supaya dibuat token baru:

```
& "C:\Program Files\OptimusSentinel\sentineld.exe" uninstall
Remove-Item "C:\ProgramData\OptimusSentinel\api.token"
& "C:\Program Files\OptimusSentinel\sentineld.exe" install --user "NAMA-PC\akun-baru" --use-existing-data
```

## Aplikasi desktop (Windows)

`sentinel.exe` berjalan tanpa hak Administrator, dengan akun yang diberi izin membaca token saat pemasangan. Yang dibutuhkan adalah Microsoft Edge WebView2 Runtime, yang sudah ada di Windows 11. Bila belum terpasang, program menampilkan petunjuknya.

| Perintah | Yang dilakukan |
|---|---|
| `sentinel.exe` | Memulai tray bila belum berjalan, lalu membuka dashboard di jendela sendiri. Bila jendelanya sudah terbuka, jendela itu yang ditampilkan. |
| `sentinel.exe tray` | Menampilkan ikon di area notifikasi, dan alert baru sebagai notifikasi. Bila akun ini tidak bisa membaca token, program langsung selesai tanpa pesan. |

Klik ikon atau notifikasi untuk membuka jendela. Notifikasi juga bisa diklik di daftar notifikasi Windows (Windows + N), termasuk setelah "Keluar"; syaratnya ada di Batasan. Klik kanan ikon untuk menu. "Keluar" menghentikan notifikasi sampai `sentinel.exe` dijalankan lagi, dan tidak menutup jendela. Klik notifikasi di daftar sesudah itu hanya membuka jendela, tanpa memulai notifikasi lagi. Menutup jendela tidak menghentikan notifikasi.

Aturan notifikasinya sama dengan `sentinel notify` di [bagian Linux](#dashboard-dan-notifikasi-linux). Alert terakhir yang sudah ditampilkan dicatat di `%LOCALAPPDATA%\OptimusSentinel\notify.json`.

Kedua perintah menerima `--port <n>` dan `--data <folder>`. Hanya ada satu jendela dan satu tray untuk tiap sesi pengguna, apa pun opsinya. Bila `sentinel.exe` dijalankan dengan port atau folder lain selagi keduanya masih terbuka, yang lama ditampilkan dan opsi yang baru diabaikan. Tutup jendela dan tray itu dulu.

Kode keluarnya 0 bila berhasil, 1 bila gagal, dan 2 bila perintah atau opsinya salah. Karena tidak punya konsol, `sentinel.exe` tidak menampilkan pesan untuk kesalahan opsi.

Sebelum membuka dashboard, setiap kali F5 ditekan, dan setiap kali sesi diperbarui, program memastikan bahwa yang menjawab memang service yang memegang token. Bila bukan, halaman lokal menjelaskannya. F5 kembali ke halaman Ringkasan.

Batasan:

- Windows yang memutuskan apakah notifikasi tampil. Semua alert tetap ada di riwayat dashboard.
- Mode Jangan Ganggu menahan alert peringatan. Alert kritis dikirim sebagai notifikasi penting, yang boleh tampil walau mode itu aktif. Syaratnya: Windows 10 build 19041 atau lebih baru, pintasan Start Menu dari installer masih ada, dan Windows mengizinkannya. Bila notifikasi penting tidak bisa dipakai, misalnya karena `sentinel.exe` dijalankan tanpa installer, alert kritis tampil sebagai notifikasi biasa dan ikut tertahan.
- Bila notifikasi Optimus Sentinel dimatikan di Settings Windows, alert peringatan dan pesan "Pemantauan drive tidak terhubung" tidak ditampilkan, juga tidak diulang setelah dinyalakan lagi. Alert kritis tetap dicoba lewat ikon.
- Alert kritis pertama tampil walau Jangan Ganggu aktif. Sesudah itu Windows bertanya apakah notifikasi penting dari Optimus Sentinel diizinkan. Selama belum diizinkan, alert kritis berikutnya hanya menunggu di daftar notifikasi saat Jangan Ganggu aktif. Izinkan di Settings, System, Notifications, Optimus Sentinel. Selama izin itu mati, keterangan ikon menyebutkannya, dan menu ikon punya pilihan "Izinkan alert kritis saat Jangan Ganggu..." yang membuka pengaturan notifikasi Windows. Program mengetahuinya dari nilai registry yang tidak didokumentasikan Microsoft, jadi di versi Windows lain petunjuk ini bisa tidak muncul.
- Klik di daftar notifikasi membuka jendela bila Optimus Sentinel dipasang dengan installer, dan notifikasi itu ditampilkan oleh ikon yang memakai port dan folder data bawaan. Selain itu, hanya klik saat notifikasinya tampil di layar yang membuka jendela, selama ikon berjalan. Notifikasi lama di daftar, dari versi yang belum mendukung klik ini, juga tidak membuka jendela.
- Untuk klik itu installer mendaftarkan alamat `optimus-sentinel:`. Situs web atau program lain juga bisa memanggilnya. Yang terjadi hanya jendela Optimus Sentinel terbuka atau tampil di depan; isi alamatnya diabaikan. Bila jendela tidak bisa dibuka lewat alamat ini, tidak ada pesan. Buka dari Start Menu untuk melihat sebabnya.
- Selama satu jam pertama setelah akun Windows baru pertama kali masuk ("quiet time"), alert peringatan yang tidak bisa ditampilkan dengan cara biasa dan harus lewat ikon tidak tampil dan tidak diulang.
- Jendela hanya membuka alamat dashboard. Jendela baru, unduhan, bingkai, dan permintaan izin ditolak. Untuk alamat lain halamannya tidak dibuka, tetapi WebView2 bisa sudah mengirim permintaannya sebelum ditolak.
- Di antara pemeriksaan service dan pembukaan halaman ada jeda beberapa milidetik. Program yang mengambil port tepat pada jeda itu bisa menampilkan halamannya sendiri di jendela, dengan alamat yang sama seperti dashboard. Selama halaman itu terbuka dan service asli kembali memakai port-nya, halaman itu bisa meminta kode sesi lewat aplikasi dan mendapat sesi penuh: membaca semua data dan mengubah pengaturan, termasuk webhook. Token sendiri tidak ikut bocor. F5 atau menutup jendela menyingkirkan halaman itu, tetapi sesi yang sudah didapat berlaku sampai 12 jam, atau sampai service dimulai ulang.
- Halaman dibuka dalam mode InPrivate, sehingga kunci sesi dan cache tidak tertinggal. WebView2 tetap menyimpan berkas kerjanya di `%LOCALAPPDATA%\OptimusSentinel\webview`.

## Pasang dengan systemd (Linux)

Langkah dan unit ini belum pernah dijalankan. Sebagai root, dari folder proyek:

```
install -m 0755 dist/sentineld /usr/local/bin/sentineld
groupadd --system --force sentinel
install -d -o root -g sentinel -m 0750 /var/lib/optimus-sentinel
install -m 0644 packaging/linux/sentineld.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now sentineld
```

Di sini folder datanya dibuat lebih dulu, karena unit itu melarang program menulis di luar folder tersebut. Anggota grup `sentinel` boleh membaca token API.

Periksa dengan `systemctl status sentineld` dan `journalctl -u sentineld`. Untuk menghapus:

```
systemctl disable --now sentineld
rm /etc/systemd/system/sentineld.service
systemctl daemon-reload
```

### Dashboard dan notifikasi (Linux)

Bagian ini juga belum pernah dijalankan. Yang dibutuhkan adalah `xdg-open` (paket `xdg-utils`) dan `notify-send` (paket `libnotify-bin` atau `libnotify`). Sebagai root, dari folder proyek, dengan `NAMA` diganti akun yang akan memakainya:

```
install -m 0755 dist/sentinel /usr/local/bin/sentinel
install -d -m 0755 /etc/systemd/user
install -m 0644 packaging/linux/sentinel-notify.service /etc/systemd/user/
usermod -aG sentinel NAMA
```

Keanggotaan grup baru berlaku setelah masuk ulang. Cara paling pasti adalah me-restart komputer. Lalu, dengan akun itu dan tanpa root:

```
sentinel open
systemctl --user daemon-reload
systemctl --user enable --now sentinel-notify
```

`sentinel open` membuka dashboard di browser. `sentinel notify`, yang dijalankan unit itu, memeriksa alert baru tiap 30 detik:

- Alert info dan alert yang lebih tua dari 7 hari tidak ditampilkan. Keduanya tetap ada di riwayat dashboard.
- Bila satu alert masuk antrean beberapa kali, misalnya karena pengingat 24 jam, hanya yang terakhir ditampilkan.
- Alert yang tercatat lebih dari satu jam sebelumnya ditampilkan dengan waktu pencatatannya. Alert itu bisa sudah selesai; keadaannya sekarang ada di dashboard.
- Lebih dari tiga alert baru sekaligus digabung menjadi satu notifikasi.
- Bila service tidak bisa dihubungi lebih dari 5 menit, satu notifikasi menyebutkannya.
- Alert terakhir yang sudah ditampilkan dicatat di `$XDG_STATE_HOME/optimus-sentinel/notify.json`, atau di `~/.local/state` bila variabel itu tidak ada, bersama ID acak database asalnya. Bila database diganti, alert 7 hari terakhir dari database yang baru ditampilkan.
- Jangan menjalankan dua `sentinel notify` sekaligus untuk akun yang sama. Tidak ada yang mencegahnya, dan setiap alert akan tampil dua kali.

Kedua perintah menerima `--port <n>` dan `--data <folder>` bila service memakai port atau folder data lain. Untuk unit itu, tambahkan opsinya lewat `systemctl --user edit sentinel-notify`, dengan baris `ExecStart=` kosong sebelum yang baru.

| Kode keluar | Arti |
|---|---|
| 0 | Berhasil, atau dihentikan |
| 1 | Token tidak bisa dibaca, service tidak bisa dihubungi oleh `open`, browser tidak bisa dibuka, atau folder keadaan untuk `notify` tidak diketahui (`XDG_STATE_HOME` dan `HOME` tidak berisi path absolut) |
| 2 | Perintah atau opsi salah |

Unit itu ikut mulai dan berhenti bersama `graphical-session.target`. Tidak semua desktop menjalankan target itu. Periksa dengan `systemctl --user is-active graphical-session.target`; bila tidak aktif, jalankan `sentinel notify` dari daftar program autostart desktop.

Periksa dengan `systemctl --user status sentinel-notify` dan `journalctl --user -u sentinel-notify`. Untuk menghapus, jalankan `systemctl --user disable --now sentinel-notify`, lalu sebagai root hapus `/etc/systemd/user/sentinel-notify.service` dan `/usr/local/bin/sentinel`.

`sentinel open` memberikan URL berisi kode sekali pakai kepada `xdg-open` sebagai argumen, jadi program lain di komputer yang sama bisa melihatnya sesaat di daftar proses. Kode itu hanya bisa dipakai satu kali, dalam 60 detik. Program lain yang lebih cepat memakainya bisa membuka dashboard, dan halaman di browser lalu gagal masuk.

## API

API hanya terbuka di `127.0.0.1`, port bawaan 47800, dan datanya hanya diberikan kepada pemegang token atau kunci sesi. Dari PowerShell, dengan akun yang disebut di `--user`, tanpa hak Administrator:

```
$token = [IO.File]::ReadAllText("C:\ProgramData\OptimusSentinel\api.token").Trim()
curl.exe -H "Authorization: Bearer $token" http://127.0.0.1:47800/api/drives
curl.exe -H "Authorization: Bearer $token" http://127.0.0.1:47800/api/alerts
```

Akun itu hanya bisa membaca `api.token`. Folder datanya sendiri tidak bisa dibuka atau dilihat isinya, jadi sebutkan path lengkapnya. Perintah `type` di Command Prompt gagal karena perlu melihat isi folder. Cara ini mengandalkan hak "Bypass traverse checking", yang secara bawaan dimiliki semua pengguna Windows; bila dicabut lewat kebijakan, token hanya terbaca dari terminal Administrator.

Di Linux, tanpa menampilkan token di daftar proses:

```
{ printf 'Authorization: Bearer '; cat /var/lib/optimus-sentinel/api.token; } | curl -H @- http://127.0.0.1:47800/api/drives
```

Contoh `curl` di atas mengirim token langsung dan tidak memeriksa siapa yang menjawab di port itu. Bila service sedang mati dan program lain memakai port 47800, program itu menerima tokennya. Pastikan service berjalan sebelum memakai cara ini.

Program bisa menghindarinya dengan membuka sesi. Token tidak ikut dikirim, dan server lebih dulu membuktikan bahwa ia memegang token yang sama:

| Permintaan | Isi | Jawaban |
|---|---|---|
| `POST /api/session/hello` | `{"nonce": c}`, `c` berupa 32 byte acak dalam base64url tanpa padding | `{"nonce": s, "proof": ...}`. Cocokkan `proof` dengan bukti `sentinel-server`, dan berhenti bila berbeda. `s` berlaku 60 detik untuk satu kali pakai. |
| `POST /api/session` | `{"nonce": s, "proof": ...}` dengan bukti `sentinel-client`, atau `{"code": kode}` | `{"session": kunci, "expires_in_seconds": 43200}`. Kunci dikirim lewat `Authorization: Bearer`, seperti token. |
| `POST /api/session/code` | Kosong, dengan token atau sesi yang dibuka lewat bukti | `{"code": kode, "expires_in_seconds": 60}`, untuk membuka satu sesi di browser |

Bukti adalah HMAC-SHA256 dengan kunci berupa teks token, atas teks `peran\nport\nc\ns` (`\n` adalah satu baris baru), ditulis dalam base64url tanpa padding. Semua sesi berakhir setelah 12 jam atau saat service berhenti.

**Keterbatasan dashboard di tab browser biasa:** browser tidak bisa memeriksa siapa yang menjawab di port itu. Bila service mati, program lain di komputer yang sama bisa mengambil port-nya dan menampilkan data palsu di tab dashboard. Program itu juga bisa menerima kunci sesi yang masih dikirim tab tersebut, dan sesi yang dibuka browser itu sesudahnya. Hal yang sama berlaku untuk URL dan rahasia webhook yang disimpan lewat tab itu. Token tidak ikut bocor, karena tidak pernah diberikan ke browser. Pastikan service berjalan sebelum memakai dashboard, terutama sebelum menyimpan webhook. Di Windows, [aplikasi desktop](#aplikasi-desktop-windows) memeriksa service lebih dulu.

Bila `api.token` dihapus, service membuat token baru saat dijalankan ulang, tetapi di Windows akun `--user` tidak lagi punya akses. Jalankan `uninstall`, lalu `install` dengan `--use-existing-data`.

## Pemakaian

Database berisi model dan nomor seri drive. Folder biasa di `C:\Program Files` hanya bisa ditulis admin, tetapi bisa dibaca semua pengguna komputer itu. Karena itu buat dulu folder yang hanya bisa dibuka SYSTEM dan Administrators, sekali saja, di PowerShell sebagai Administrator:

```
mkdir "C:\Program Files\OptimusSentinel\data"
icacls "C:\Program Files\OptimusSentinel\data" /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F"
```

`S-1-5-18` adalah SYSTEM dan `S-1-5-32-544` adalah grup Administrators; namanya berbeda di Windows berbahasa lain. Perintah ini aman di sini karena pengguna biasa tidak bisa menyiapkan folder di `C:\Program Files` lebih dulu.

Lalu, masih di sana (sesuaikan path `smartctl` dengan lokasi pemasangan):

```
dist\sentineld.exe once --db "C:\Program Files\OptimusSentinel\data\once.db" --smartctl "C:\Program Files\smartmontools\bin\smartctl.exe"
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

Jangan jalankan `once` pada database milik service atau `run` yang sedang berjalan (`sentinel.db` di folder datanya). Tidak ada yang mencegahnya, padahal keduanya tidak saling menunggu, sehingga alert yang baru ditandai sudah dilihat bisa terbuka lagi dan diingatkan ulang. Pakai file database lain, seperti pada contoh di atas.

Jangan juga jalankan `run` pada folder data milik service yang sedang berjalan. Yang kedua berhenti dengan pesan bahwa folder datanya sudah dipakai; hentikan service itu dulu, atau pakai `--data` dengan folder lain.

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
| `sentineld.lock` | Penanda bahwa folder sedang dipakai. Isinya kosong, dan file itu tetap ada setelah program berhenti. |
| `sentineld.log` | Log. Setelah 5 MB diganti namanya menjadi `sentineld.log.1`, yang menimpa file lama. |

Program berhenti dengan kode keluar 1 bila folder data atau `smartctl` bisa diubah pengguna biasa, `config.json` rusak (file itu tidak ditimpa), atau folder data sedang dipakai `sentineld` lain. Selama berhenti, tidak ada drive yang dipantau.

Bila database rusak atau tidak bisa dibuka, `run` tetap memantau: drive dinilai dari pembacaan saat itu saja, hanya alert kritis yang dikirim, langsung ke webhook, dan API tidak tersedia. Tanpa webhook, alert kritis hanya tercatat di log. Masalahnya dicatat di log, dan di Event Viewer bila berjalan sebagai service. Database dicoba lagi pada setiap siklus dan dipakai begitu bisa dibuka. File yang rusak tidak pernah dihapus, dipindah, atau dibuat ulang oleh program; pindahkan sendiri bila ingin memulai database baru.

Bila port sudah dipakai atau `api.token` bermasalah, drive tetap dipantau dan webhook tetap dikirim. API dicoba lagi tiap 30 detik, dan sebabnya tercatat di log.

Di Windows, rahasia webhook hanya bisa dibuka oleh akun yang menyimpannya. Bila `run` dijalankan dengan akun lain, alert tetap masuk antrean dan log menyebut bahwa URL serta rahasianya perlu diisi ulang.

### Webhook

Bagian ini untuk `once`. Pada `run`, webhook diatur di halaman Pengaturan dashboard atau lewat API, dengan rahasia 16 sampai 512 byte, dan alert yang gagal terkirim dicoba lagi sampai 7 hari. Dashboard tidak menunjukkan apakah kiriman sampai; kegagalan dicatat di `sentineld.log`. Saat webhook pertama kali diatur, semua alert peringatan dan kritis yang masih terbuka dan belum pernah dicoba dikirim ikut dikirim, paling lambat setelah pembacaan drive berikutnya. Bila webhook diganti, alert yang masih menunggu langsung dicoba lagi.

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
- Selama database tidak bisa ditulis, alert kritis yang belum tersimpan dikirim lagi pada setiap proses `once`. Pada `run`, alert itu dikirim lagi setelah 24 jam, bila memburuk, atau bila `run` dimulai ulang. Tanpa database, tren, suhu, dan drive yang hilang tidak bisa dinilai.
- Drive yang hilang dari pemindaian dihitung gagal dibaca sampai alert-nya muncul (3 kali berturut-turut), lalu tetap ditampilkan sampai 7 hari sejak terakhir terlihat. Ini juga berlaku untuk drive USB yang sengaja dicabut.
- Dua drive dengan model dan nomor seri sama dibedakan lewat WWN, atau lewat path bila WWN tidak ada. Pada kasus kedua, perubahan path dapat memulai histori baru.
- Pada `once`, alert yang gagal terkirim tetap tersimpan di database, tetapi pengirimannya tidak diulang pada proses berikutnya. Pengecualiannya alert kritis yang masih terbuka, yang diingatkan lagi setelah 24 jam.
- Database tidak pernah dibersihkan otomatis.

## Lisensi

Optimus Sentinel dirilis dengan [lisensi MIT](LICENSE).

## Lisensi pustaka

Teks lisensi semua yang dimuat kedua program Windows ikut dipasang sebagai `LISENSI-PIHAK-KETIGA.txt`: Go, modul Go, paket npm di dashboard, dan `WebView2Loader.dll` dari Microsoft. `build.ps1` membuat file itu dengan `go run ./internal/licenses --out <file>`, yang gagal bila ada yang tidak punya teks lisensi. Bila program dibagikan tanpa installer, sertakan file itu.
