# GoBackup Web (Golang)

Aplikasi web ringan berbasis **Go 1.22+** dengan UI **Tailwind CSS (light minimal modern)** untuk backup **MySQL** (prioritas utama) dan **File/Folder (Lokal & Remote SFTP/SSH)** secara **terjadwal (cron)** ke **Cloudflare R2**, **AWS S3 / S3-Compatible (MinIO, Wasabi, Spaces)**, dan **Google Drive**.

Berjalan native di **Linux VPS** (wajib `root` atau `sudo su`) via **systemd** — tanpa Docker.

## Fitur Lengkap
- **Initial Admin Setup (bcrypt di SQLite)**: saat pertama kali dibuka, web panel meminta membuat akun admin baru (password minimal 8 karakter, disimpan sebagai hash `bcrypt` di tabel `users` SQLite). Endpoint setup otomatis dikunci permanen setelah admin pertama dibuat.
- **MySQL Backup (`mysqldump` / `mariadb-dump`)**: stream langsung ke `.sql.gz` dengan kompresi paralel multi-core (`klauspost/pgzip`), password lewat env `MYSQL_PWD`, opsi `--single-transaction`, `--routines`, `--triggers`, `--events`, semua DB (kosong / `*`) atau multiple DB dipisah koma, plus tombol **Test Koneksi MySQL**.
- **File / Folder Backup (Lokal & Remote SFTP/SSH)**: kompresi paralel `.tar.gz` (`pgzip`) dengan filter `exclude`, autentikasi Password atau SSH Private Key PEM (**termasuk `key_passphrase`**), dukungan opsional `known_hosts` ketat, plus tombol **Test Koneksi SFTP**.
- **Format Timestamp & Zona Waktu**: format timestamp pada nama file backup dan jam log run bisa diatur dari menu **Pengaturan** (preset/custom token `YYYY YY MM DD HH mm ss`, timezone IANA default `Asia/Jakarta`).
- **MikroTik Backup (`.rsc.gz`)**: konek ke router via **SSH** (port 22, password atau private key), jalankan `/export compact` (default, tanpa secret) atau `/export` penuh + opsi `show-sensitive` (RouterOS v7), lalu kompres hasilnya menjadi `.rsc.gz` — ikut pipeline verifikasi SHA-256, enkripsi, multi-destinasi, retensi, dan tombol **Test Koneksi MikroTik**.
- **Verifikasi Integritas & Checksum**: setiap arsip diverifikasi single-pass (`gzip` CRC/EOF) dan dihitung `SHA-256` sebelum enkripsi/upload. Gagal verifikasi otomatis menghentikan job.
- **Multi-Destinasi, Pagination & Auto-Retry**: upload ke **Cloudflare R2 + S3 + Google Drive** sekaligus dengan **auto-retry 3x** (backoff `2s`, `5s`, `10s`), retensi otomatis (simpan N terbaru), pagination penuh (`ListObjectsV2` / `NextPageToken`), **Test Koneksi**, serta modal **Daftar File, Download & Hapus**.
- **Enkripsi Streaming AES-256-GCM (`.gz.enc`)**: enkripsi per chunk **4 MB** (anti-OOM untuk arsip besar) dengan format `GBENC1` + uint32 chunk size + repeated `[12-byte nonce][uint32 len][ciphertext+tag]`.
- **Enkripsi Kredensial At-Rest di SQLite**: token Telegram, secret webhook, secret S3/R2, Service Account JSON, password MySQL/SFTP, SSH private key/passphrase, dan encryption key otomatis dienkripsi di `./data/gobackup.db` memakai `MASTER_KEY` (fallback ke `SESSION_SECRET`).
- **Notifikasi Telegram & Webhook (WhatsApp gateway / Discord / Slack)**: kirim alert gagal/parsial saja atau termasuk sukses, lengkap dengan tombol **Kirim Test Notifikasi**.
- **Cek Sisa Disk & Auto-Cleanup `TMP_DIR`**: membatalkan backup secara aman sebelum disk VPS penuh jika ruang kosong di bawah `min_free_disk_mb` (default `500 MB`), dan membersihkan sisa file temp yatim saat service startup.
- **Keamanan Login**: session cookie `HttpOnly` bertanda tangan HMAC (auto-persist di `DATA_DIR/.session_secret` jika env kosong), flag `Secure` otomatis di HTTPS, dan **rate limiter anti brute-force** (maks. 5 gagal / 5 menit per IP, membaca `CF-Connecting-IP` & `X-Forwarded-For`).
- **Snapshot Database Panel**: export/download 1-klik `gobackup.db` yang konsisten (`VACUUM INTO`) dari menu **Pengaturan**.
- **Healthcheck & Graceful Shutdown**: endpoint `GET /healthz`, timeout HTTP header/idle, dan shutdown bersih hingga 15 detik.

## Dokumentasi Setup Storage
- [Cloudflare R2](docs/storage-r2.md)
- [AWS S3 & S3-Compatible (MinIO, Wasabi, Spaces)](docs/storage-s3.md)
- [Google Drive (Service Account)](docs/storage-gdrive.md)
- Indeks lengkap: [docs/README.md](docs/README.md)

## Instalasi di VPS (wajib root / `sudo su`)
`install.sh` dan `update.sh` otomatis memakai binary pre-built `./gobackup-web` jika tersedia di folder yang sama, atau fallback ke `go build` jika tidak ada:
```bash
sudo su -
cd /path/to/gobackup-web
bash install.sh            # install binary, .env, & systemd service (User=root)
bash update.sh             # ganti binary / rebuild & restart (data & .env aman)
bash uninstall.sh          # hapus service & binary (data tetap disimpan)
bash uninstall.sh --purge  # hapus total termasuk data & .env
```
Setelah service aktif, buka `http://<IP_VPS>:8080` (atau domain reverse proxy Nginx Anda) untuk membuat **akun admin pertama**.

## Build & Unit Test Manual
```bash
go mod tidy
go test ./...
CGO_ENABLED=0 go build -o gobackup-web .
```

## Cara Dekripsi File `.gz.enc` (Format `GBENC1`)
File `.enc` menggunakan streaming chunked AES-256-GCM:
`"GBENC1"` (6 byte) + `chunk_size` (4 byte uint32 BE) + pengulangan `[12-byte nonce][4-byte uint32 BE len][ciphertext + 16-byte tag]`, key = `SHA256(passphrase)`.

```python
import hashlib, struct
from cryptography.hazmat.primitives.ciphers.aead import AESGCM

key = hashlib.sha256(b"PASSPHRASE_ANDA").digest()
aesgcm = AESGCM(key)

with open("backup.sql.gz.enc", "rb") as fin, open("backup.sql.gz", "wb") as fout:
    magic = fin.read(6)
    if magic != b"GBENC1":
        raise ValueError(f"Format tidak dikenal: {magic!r}")
    (chunk_size,) = struct.unpack(">I", fin.read(4))
    while True:
        nonce = fin.read(12)
        if not nonce:
            break
        (ct_len,) = struct.unpack(">I", fin.read(4))
        ct = fin.read(ct_len)
        fout.write(aesgcm.decrypt(nonce, ct, None))
```
