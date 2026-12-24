# Setup AWS S3 & S3-Compatible

GoBackup memakai S3 API (`PutObject`/multipart, `ListObjectsV2`, `GetObject`, `DeleteObject`, `HeadBucket`) — bisa untuk AWS S3 asli maupun layanan S3-compatible seperti MinIO, Wasabi, DigitalOcean Spaces, dan lainnya.

## A. AWS S3

### 1. Buat bucket

1. Buka **AWS Console → S3 → Create bucket**.
2. Tentukan nama bucket (globally unique) dan **Region** (mis. `ap-southeast-1`). Catat region-nya.
3. Bucket boleh tetap private (Block all public access aktif).

### 2. Buat IAM user & policy

1. Buka **IAM → Policies → Create policy → JSON** dan pakai template minimal berikut (ganti `NAMA_BUCKET`):
   ```json
   {
     "Version": "2012-10-17",
     "Statement": [
       {
         "Sid": "ListBucket",
         "Effect": "Allow",
         "Action": ["s3:ListBucket", "s3:GetBucketLocation"],
         "Resource": ["arn:aws:s3:::NAMA_BUCKET"]
       },
       {
         "Sid": "Objects",
         "Effect": "Allow",
         "Action": ["s3:PutObject", "s3:GetObject", "s3:DeleteObject"],
         "Resource": ["arn:aws:s3:::NAMA_BUCKET/*"]
       }
     ]
   }
   ```
   Jika memakai **Prefix Folder**, boleh mempersempit resource objek menjadi `arn:aws:s3:::NAMA_BUCKET/prefix/*`.
2. Buka **IAM → Users → Create user** (tanpa console access), lampirkan policy di atas.
3. Buat **Access key** (pilih *Application running outside AWS*), salin **Access Key ID** dan **Secret Access Key**.

### 3. Isi form destinasi

| Field | Nilai |
|---|---|
| Tipe Storage | **AWS S3 / S3-Compatible** |
| Endpoint URL | **kosongkan** (otomatis ke endpoint AWS); boleh juga `https://s3.<region>.amazonaws.com` |
| Region | region bucket, mis. `ap-southeast-1` (jika kosong default `us-east-1`) |
| Bucket | nama bucket |
| Prefix Folder | opsional |
| Access Key ID / Secret Access Key | dari IAM user |
| Gunakan Path-Style URL | **tidak** dicentang |

Simpan → **Test Koneksi**.

### Troubleshooting AWS

| Gejala | Penyebab | Solusi |
|---|---|---|
| `PermanentRedirect` / `AuthorizationHeaderMalformed` | Region di form tidak sama dengan region bucket | Isi Region sesuai region bucket saat dibuat |
| `AccessDenied` saat Test | Policy tidak mengizinkan `s3:ListBucket` / `HeadBucket` | Tambahkan `s3:ListBucket` pada ARN bucket |
| `AccessDenied` saat upload | Policy objek kurang `s3:PutObject` (atau prefix tidak cocok dengan ARN) | Sesuaikan resource ARN dengan prefix |
| `NoSuchBucket` | Nama bucket/region salah | Cek ulang nama & region bucket |

## B. S3-Compatible

Semua layanan di bawah masuk lewat tipe **AWS S3 / S3-Compatible** dengan Endpoint diisi.

### MinIO

1. Siapkan server MinIO dan bucket (via console MinIO atau `mc mb myminio/gbackup`).
2. Buat user/access key di MinIO Console (atau `mc admin user add`), beri akses read/write ke bucket.
3. Isi form:
   - Endpoint URL: `http://alamat-minio:9000` (atau `https://...` jika di belakang TLS)
   - Region: `us-east-1` (default aman untuk MinIO)
   - Bucket: `gbackup`
   - **Gunakan Path-Style URL: dicentang** (wajib untuk MinIO)
   - Access Key ID & Secret Access Key: dari MinIO

### Wasabi

- Endpoint URL: `https://s3.wasabisys.com` (atau endpoint region, mis. `https://s3.ap-southeast-1.wasabisys.com`)
- Region: sesuai region bucket Wasabi (mis. `ap-southeast-1` / `us-east-1`)
- Path-Style: tidak dicentang
- Kredensial: Access Key + Secret Key dari Wasabi Console (sub-account/bucket policy perlu izin baca/tulis/list/hapus)

### DigitalOcean Spaces

- Endpoint URL: `https://<region>.digitaloceanspaces.com` (mis. `https://sgp1.digitaloceanspaces.com`)
- Region: `<region>` (mis. `sgp1`)
- Bucket: nama Space
- Path-Style: tidak dicentang
- Kredensial: Spaces Access Key + Secret Key

### Catatan kompatibilitas

- Fitur yang dipakai GoBackup hanya operasi S3 standar di atas; tidak memakai ACL, bucket policy, atau fitur AWS khusus.
- Jika layanan S3-compatible memakai endpoint virtual-host style yang tidak didukung, aktifkan **Gunakan Path-Style URL**.
- Retensi dan daftar file berjalan lewat `ListObjectsV2` — pastikan akun punya izin list pada prefix yang dipakai.
