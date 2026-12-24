# Dokumentasi GoBackup Web

Panduan setup destinasi penyimpanan (storage) untuk GoBackup:

- [Cloudflare R2](storage-r2.md)
- [AWS S3 & S3-Compatible (MinIO, Wasabi, Spaces)](storage-s3.md)
- [Google Drive (Service Account)](storage-gdrive.md)

## Ringkasan field per tipe

| Field | Cloudflare R2 | AWS S3 / S3-Compatible | Google Drive |
|---|---|---|---|
| Endpoint URL | `https://<account_id>.r2.cloudflarestorage.com` | Kosong untuk AWS; wajib untuk MinIO/Wasabi/Spaces | — |
| Region | `auto` (default) | Region bucket (mis. `ap-southeast-1`); default `us-east-1` | — |
| Bucket | Nama bucket R2 | Nama bucket S3 | — |
| Prefix Folder | Opsional (mis. `vps-sg1`) | Opsional | — |
| Access Key ID / Secret Access Key | Dari API Token R2 | Dari IAM user / akun S3-compatible | — |
| Path-Style URL | Tidak dicentang | Tidak dicentang (AWS); **dicentang** untuk MinIO | — |
| Folder ID | — | — | ID folder tujuan dari URL Google Drive |
| Service Account JSON | — | — | Isi utuh file key JSON service account |

## Hal umum

- **Lokasi menu**: sidebar **Destinasi Storage** → **Tambah Destinasi** → pilih **Tipe Storage**.
- **Test Koneksi**: tombol pada kartu destinasi. Untuk R2/S3 memanggil `HeadBucket` (butuh izin list bucket); untuk Google Drive mengecek akses ke folder tujuan.
- **Daftar File**: tombol pada kartu destinasi untuk melihat, mengunduh, dan menghapus file backup di storage tersebut.
- **Enkripsi kredensial**: Access Key, Secret Key, dan Service Account JSON disimpan terenkripsi (AES-256-GCM) di database SQLite `./data/gobackup.db` memakai `MASTER_KEY` (fallback `SESSION_SECRET`). Pastikan keduanya dipertahankan saat pindah server; jika hilang, secret perlu diisi ulang.
- **Prefix**: jika diisi, semua objek disimpan di bawah folder/prefix tersebut (`prefix/nama-file`). List, download, dan hapus hanya menyentuh area prefix/milik destinasi.
- **Retensi**: angka **Retensi (N terbaru)** pada job dijalankan setelah upload sukses per destinasi — hanya objek dengan prefix `<nama-job>-<tipe>-` yang dihitung, jadi backup job lain di bucket/folder yang sama tidak ikut terhapus. Retensi `0` = simpan semua.
- **Lifecycle rule** di sisi bucket (mis. expiry otomatis di cloud) tidak diatur oleh aplikasi; atur manual di dashboard penyedia jika perlu.
