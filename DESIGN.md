# Arah Visual Optimus Sentinel

Sumber: prompt desain, mockup gambar, dan contoh kode dari pengguna (2026-12-24). Bagian "Usulan" berasal dari penulis dan belum disetujui, kecuali yang ditandai disetujui.

## Karakter

Perangkat lunak desktop modern, mode gelap, nuansa keamanan siber. Vektor datar, batas panel tegas, sans-serif yang tajam.

## Warna

| Peran | Nilai |
|---|---|
| Latar utama | `#0F172A` / `#131B2E` |
| Sidebar | `#111827` |
| Kartu | `#1E293B` |
| Garis batas | `#334155` |
| Aksen cyan | `#06B6D4` |
| Aksen hijau emerald | `#10B981` |
| Amber (suhu hangat) | `#F59E0B` |
| Teks utama | `#F8FAFC` |
| Teks redup | `#94A3B8` |

Glow tipis pada aksen cyan dan hijau.

## Tata letak

- Judul jendela: ikon perisai, "OPTIMUS SENTINEL", versi.
- Sidebar kiri dengan ikon dan penanda halaman aktif; lencana status perlindungan di bawah.
- Atas: judul halaman dan pil status sistem.
- Tengah: gauge lingkaran besar (kiri) dan daftar drive berkartu (kanan).
- Bawah: tiga kartu (grafik suhu, grafik aktivitas, peta sektor).

## Usulan

- Dial: ENERGY 2 / RHYTHM 2 / MOTION 1.
- Glow hanya pada gauge dan item aktif.
- Amber hanya saat suhu melewati ambang peringatan drive.
- `#F87171` (merah): status "Risiko meningkat" dan "Kritis", pada ikon dan busur gauge. Ditambahkan saat implementasi, disetujui pengguna 2026-12-25.
- `#64748B` (abu-abu): garis batas tombol, pil status, dan kotak pemberitahuan, karena `#334155` tidak mencapai kontras 3:1. Ditambahkan saat implementasi, disetujui pengguna 2026-12-25.
- Kontras semua pasangan warna diperiksa terhadap WCAG AA sebelum dipakai.

## Bentrokan dengan spec

Pengguna menyetujui saran pengganti di bawah pada 2026-12-24. Stack tetap Go dengan jendela WebView2.

| Elemen mockup | Masalah | Usulan pengganti |
|---|---|---|
| "SECURE • 0 THREATS", "EXCELLENT (OPTIMAL)" | Spec melarang menyatakan drive aman; program tidak mendeteksi ancaman | Jumlah alert aktif dan status skor ("Tidak ada tanda masalah") |
| "98% OVERALL STORAGE HEALTH" | Rata-rata menyembunyikan drive buruk | Skor drive terendah, dengan nama drive dan keyakinan |
| "Estimated Lifespan: 4.8 Years" | Yang bisa diperkirakan hanya sisa keausan SSD | Rentang, atau "belum bisa diperkirakan" |
| Sector Health Map | SMART hanya memberi jumlah sektor, bukan posisinya | Panel counter error per drive |
| Benchmark & Speed | Menulis ke drive | Dihapus |
| Fan | Mengendalikan hardware | Halaman "Suhu" tanpa kontrol kipas |
| Bad Sector Scan | Pindai permukaan di luar lingkup | Dihapus |
| Disk Activity / IOPS | Fitur baru di luar spec (bisa dibaca dari OS) | Grafik data tertulis; IOPS ditunda |
| Kapasitas terpakai | Perlu memetakan partisi ke drive fisik | Kapasitas total di MVP, terpakai ditunda |

Angka dan nama drive di mockup hanya contoh; aplikasi hanya menampilkan data yang terbaca.
