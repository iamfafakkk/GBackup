# GoBackup Web

Panel backup Go untuk VPS Linux. Backup terjadwal MySQL, file (lokal/SFTP), dan konfigurasi MikroTik ke Cloudflare R2, S3-compatible, atau Google Drive. UI Tailwind, data di SQLite, jalan sebagai service systemd.

## Fitur

- **MySQL**: `mysqldump` ke `.sql.gz` (pgzip), opsi `--single-transaction`, `--routines`, `--triggers`, `--events`, multi DB. Tabel tertentu bisa disimpan strukturnya saja (tanpa data) lewat **Kecualikan Data Tabel**, ada **Scan Tabel** dari `information_schema`.
- **File**: lokal atau SFTP/SSH ke `.tar.gz`, filter exclude, password atau private key.
- **MikroTik**: SSH `/export` compact/penuh ke `.rsc.gz`.
- **Destinasi**: R2, S3/MinIO/Wasabi/Spaces, Google Drive (Service Account atau OAuth). Multi-destinasi, retry 3x, retensi N terbaru per job.
- **Lainnya**: verifikasi gzip + SHA-256, enkripsi AES-256-GCM opsional, log realtime SSE, notifikasi Telegram/webhook, format timestamp + timezone, batas disk TMP_DIR, snapshot SQLite, halaman ber-URL (`?page=`).

## Kebutuhan

- Go 1.25 untuk build.
- VPS Linux dengan systemd (instalasi via `install.sh`).
- `mysql`/`mariadb` + `mysqldump`/`mariadb-dump` di PATH untuk job MySQL. Client MySQL 9 tidak punya plugin `mysql_native_password`; pakai client 8.x atau MariaDB kalau server masih memakai autentikasi itu.

## Konfigurasi `.env`

| Variabel | Default | Keterangan |
|---|---|---|
| `APP_ADDR` | `:8080` | Alamat HTTP |
| `DATA_DIR` | `./data` | Database, secret, data panel |
| `TMP_DIR` | `./data/tmp` | File sementara saat backup |
| `SESSION_SECRET` | acak | Kunci HMAC cookie session |
| `MASTER_KEY` | fallback `SESSION_SECRET` | Kunci enkripsi kredensial di database |

## Instalasi VPS

```bash
sudo su -
cd /path/to/gobackup-web
bash install.sh            # binary, .env, service systemd
bash update.sh             # update binary / rebuild lalu restart
bash uninstall.sh          # hapus service + binary (data tetap)
bash uninstall.sh --purge  # hapus semua termasuk data dan .env
```

Buka `http://IP_VPS:8080` lalu buat akun admin pertama. Contoh Nginx: `deploy/example.nginx.conf`.

## Development

```bash
go run .                   # http://localhost:8080
go test ./...
CGO_ENABLED=0 go build -o gobackup-web .
```

## Cara pakai

1. Tambah destinasi di **Destinasi Storage**, klik **Test Koneksi**.
2. Buat job di **Jadwal Backup** (tipe, jadwal cron, destinasi).
3. **Run Now**, lihat progres lewat **Log**.
4. Untuk MySQL, klik **Scan Tabel** lalu centang tabel yang datanya tidak perlu di-dump.

## Setup storage

- [Cloudflare R2](docs/storage-r2.md)
- [AWS S3 / MinIO / Wasabi / Spaces](docs/storage-s3.md)
- [Google Drive (Service Account & OAuth)](docs/storage-gdrive.md)
- Ringkasan: [docs/README.md](docs/README.md)

## Dekripsi `.gz.enc`

Format: `"GBENC1"` + `chunk_size` (uint32 BE) + berulang `[nonce 12B][len uint32 BE][ciphertext+tag]`. Key = `SHA256(passphrase)`.

```python
import hashlib, struct
from cryptography.hazmat.primitives.ciphers.aead import AESGCM

aesgcm = AESGCM(hashlib.sha256(b"PASSPHRASE_ANDA").digest())
with open("backup.sql.gz.enc", "rb") as fin, open("backup.sql.gz", "wb") as fout:
    assert fin.read(6) == b"GBENC1"
    struct.unpack(">I", fin.read(4))
    while nonce := fin.read(12):
        (n,) = struct.unpack(">I", fin.read(4))
        fout.write(aesgcm.decrypt(nonce, fin.read(n), None))
```

## Catatan

- Simpan `MASTER_KEY` dan `SESSION_SECRET`. Kalau `MASTER_KEY` hilang, kredensial di database tidak bisa dibuka.
- OAuth Google Drive: Publish app di consent screen; status Testing membuat refresh token kedaluwarsa sekitar 7 hari.
