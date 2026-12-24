# DESIGN.md — GoBackup Web

Reading this as: internal ops console for VPS admins managing scheduled backups, in a light, utilitarian console language, dial ENERGY 1 / RHYTHM 1 / MOTION 1.

## Identity
- Alat operasional harian (bukan landing page): informasi padat, aksi cepat, status jelas.
- Nada visual: tenang, netral, light theme tetap (console selalu terang; bukan dark mode).
- Focal point per layar: judul halaman + tabel/kartu utama; aksi sekunder meredup ke tombol outline netral.

## Dials
- ENERGY 1: sapaan minimal, tanpa dekorasi besar, tanpa gradient/glow/ilustrasi.
- RHYTHM 1: struktur konsisten antar halaman (header halaman -> banner loading/error -> konten tabel/kartu/form) karena user berpindah tab sambil memantau backup.
- MOTION 1: hanya hover/focus state dan transisi sidebar mobile; tidak ada animasi dekoratif. Semua motion berhenti di `prefers-reduced-motion`.

## Palette (R-29)
- Core: white/slate neutrals (background, border, text).
- Primary color: **blue** — `blue-600` (#2563eb) untuk tombol utama/logo/aksi utama, `blue-700` hover/teks link aktif, `blue-50`/`blue-200` permukaan lembut (nav aktif, tombol test/scan, focus ring), `blue-500` ring fokus.
- Warna semantik hanya untuk status/feedback nyata: `emerald` (Sukses, job Aktif), `amber` (Parsial/peringatan), `rose` (Gagal/danger).
- Badge tipe job/destinasi memakai neutral `slate-100` (label teks sudah membedakan; warna tidak membawa arti tambahan).

## Typography (R-06)
- Font utama: **Plus Jakarta Sans** (Google Fonts). Alasan: desain huruf buatan Indonesia, bersih dan ramah untuk console admin berbahasa Indonesia; angka tabular-friendly untuk tabel statistik.
- Monospace: **JetBrains Mono** khusus nilai teknis (host, path, cron, key, ID) karena jelas membedakan 0/O dan 1/l di alamat dan checksum.
- Pemuatan Google Fonts non-blocking: `preconnect` + stylesheet `media="print" onload="this.media='all'"` dengan fallback system stack, jadi tidak menahan render awal (R-40).

## Radius (R-11)
- Skala: kartu/modal `rounded-xl` / `rounded-2xl`, kontrol (input, tombol, tombol aksi) `rounded-lg`, status chip (Sukses/Parsial/Gagal/Aktif) `rounded-full`.
- `rounded-full` hanya untuk status chip dan indikator loading, bukan untuk tombol aksi.

## Shadow (R-12)
- Tanpa shadow pada kartu/tabel/form: pemisahan memakai border `slate-200` + background putih di atas `slate-50`.
- Shadow hanya untuk elemen mengambang: modal (`shadow-xl`) dan toast (`shadow-lg`), menandakan elevasi overlay.

## Icons (R-04)
- Set Lucide dipilih karena stroke 1.5px konsisten dan tersedia lokal via CDN, cocok dengan kontrol console yang rapat.
- Setiap ikon dipilih semantik: `cloud-upload` (identitas backup), `calendar-clock` (jadwal), `hard-drive` (destinasi), `scroll-text` (riwayat), `settings` (pengaturan), `play` (run), `plug` (test koneksi), `folder-open` (daftar file), `database` (database), `eye`/`pencil`/`trash-2` (lihat/edit/hapus). Ikon dekoratif diberi `aria-hidden="true"`; tombol ikon-saja memakai `aria-label`.

## Spacing & Layout (R-05)
- Grid 4px (`space-y-*`, `gap-*`); kartu `p-5`/`p-6`; jarak antar section `space-y-5/6`.
- Layout admin klasik: sidebar tetap di kiri (mobile drawer), konten utama `max-w-[1440px]`.
- Kartu statistik identik karena KPI memang setara; tabel job/riwayat punya kolom aksi di kanan.

## Copy (R-02, R-15, R-16)
- Bahasa Indonesia ringkas, istilah teknis dipertahankan (TMP_DIR, SHA-256, cron) karena audiens admin VPS.
- Tanpa em dash; label aksi spesifik ("Run Now", "Test Koneksi", "Hubungkan Google Drive", "Simpan Pengaturan").

## Accessibility
- Kontras teks minimal `text-slate-600` di atas putih/slate-50; tidak ada `text-slate-400`.
- Semua form field punya `<label for>` atau label pembungkus; tombol ikon punya `aria-label`; modal `role="dialog"`, `aria-modal`, `aria-labelledby`, bisa ditutup Escape, dan fokus dikelola.
- Target sentuh mobile minimal 44px (`@media (max-width: 1024px)`).
