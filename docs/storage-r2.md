# Setup Cloudflare R2

Cloudflare R2 kompatibel dengan S3 API dan tidak memerlukan Endpoint per bucket — cukup endpoint akun.

## 1. Buat bucket

1. Buka dashboard Cloudflare → menu **R2 Object Storage**.
2. Klik **Create bucket**, beri nama (mis. `gbackup`), pilih lokasi, buat.
3. Di halaman bucket, catat **Bucket name** dan lihat **S3 API endpoint** yang formatnya:
   ```
   https://<account_id>.r2.cloudflarestorage.com
   ```
   Bagian `<account_id>` sama untuk semua bucket di akun Cloudflare tersebut.

## 2. Buat API Token (kredensial S3)

1. Di halaman R2 → **Manage R2 API Tokens** (atau **API Tokens** di sidebar R2) → **Create API token**.
2. Isi:
   - Permission: **Object Read & Write**
   - Specify bucket: pilih bucket yang dipakai (atau semua bucket)
   - TTL: opsional / selamanya
3. Setelah dibuat, salin:
   - **Access Key ID**
   - **Secret Access Key** — hanya ditampilkan sekali; kalau hilang harus buat token baru.

> Pastikan token dibuat di akun Cloudflare yang sama dengan endpoint yang dipakai. Token dari akun lain akan ditolak walaupun nama bucket sama.

## 3. Isi form destinasi

Di GoBackup → **Destinasi Storage** → **Tambah Destinasi**:

| Field | Nilai |
|---|---|
| Nama | bebas, mis. `Cloudflare R2` |
| Tipe Storage | **Cloudflare R2** |
| Endpoint URL | `https://<account_id>.r2.cloudflarestorage.com` |
| Region | `auto` |
| Bucket | `gbackup` |
| Prefix Folder | opsional, mis. `server-jkt` |
| Access Key ID | dari API Token |
| Secret Access Key | dari API Token |
| Gunakan Path-Style URL | **tidak** dicentang |

Klik **Simpan**, lalu **Test Koneksi**.

## 4. Hubungkan ke job backup

Buka menu **Jadwal Backup** → **Tambah Job Backup** → pilih destinasi R2 di bagian **Destinasi Penyimpanan** → simpan → **Run Now** untuk uji coba.

## Troubleshooting

| Gejala | Penyebab umum | Solusi |
|---|---|---|
| `AccessDenied` / `403 Forbidden` saat Upload atau Test | Token tidak punya izin Object Read & Write, atau bucket di luar scope token | Buat ulang token dengan permission **Object Read & Write** dan bucket yang benar |
| `SignatureDoesNotMatch` | Secret Access Key salah/terpotong, atau Endpoint memakai account ID akun lain | Salin ulang Access Key ID + Secret Access Key, cocokkan `<account_id>` di Endpoint dengan halaman R2 |
| `HeadBucket 403` hanya saat Test, upload lain normal | Token hanya diberi izin objek tanpa izin list bucket | Buat token dengan scope bucket yang mencakup izin list, atau pakai token **Object Read & Write** dengan bucket yang dipilih |
| Upload sukses tapi file tidak terlihat di dashboard R2 | Prefix folder diisi | Cek di bawah folder sesuai **Prefix Folder** |
| `NoSuchBucket` | Nama bucket salah | Salin ulang nama bucket persis (huruf kecil, tanpa spasi) |

## Catatan

- R2 tidak butuh public access/CORS untuk dipakai GoBackup; akses S3 API dengan token sudah cukup.
- Retensi otomatis GoBackup menghapus objek berdasarkan prefix job. Kalau ingin expiry berbasis umur, atur **Object lifecycle rules** di bucket secara terpisah.
