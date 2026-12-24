# Setup Google Drive

GoBackup mendukung dua cara akses Google Drive:

1. **Service Account** — cocok untuk **Shared Drive** (Google Workspace). Service account tidak punya kuota penyimpanan sendiri, jadi upload ke folder My Drive pribadi akan gagal `storageQuotaExceeded`.
2. **OAuth akun Google** — pakai kuota akun Google pribadimu sendiri (Drive Saya), cocok untuk folder di My Drive pribadi.

## Cara A: OAuth Akun Google (Drive Saya pribadi)

### 1. Aktifkan Google Drive API

1. Buka [Google Cloud Console](https://console.cloud.google.com/) → buat/pilih project.
2. **APIs & Services → Library** → cari **Google Drive API** → **Enable**.

### 2. Atur OAuth consent screen

1. **APIs & Services → OAuth consent screen** → pilih **External** → isi nama aplikasi & email.
2. Tambahkan akun Gmail kamu sebagai **Test user**.
3. Saat aplikasi masih berstatus **Testing**, refresh token Google kedaluwarsa setelah ±7 hari. Untuk pemakaian jangka panjang: klik **Publish app** (status *In production*). Saat consent nanti muncul peringatan "Google hasn't verified this app" → pilih **Advanced → Go to ... (unsafe)**.

### 3. Buat OAuth Client ID

1. **APIs & Services → Credentials → Create Credentials → OAuth client ID**.
2. Application type: **Web application**.
3. Di **Authorized redirect URIs**, tambahkan Redirect URI yang ditampilkan di form destinasi GoBackup, formatnya:
   ```
   http://localhost:8080/api/oauth/gdrive/callback
   ```
   (atau `https://domain-panel-anda/api/oauth/gdrive/callback` untuk produksi — pakai tombol **Salin** di form, harus sama persis).
4. Simpan, salin **Client ID** dan **Client Secret**.

### 4. Hubungkan di GoBackup

1. **Destinasi Storage** → **Tambah Destinasi** → Tipe **Google Drive (Service Account)**.
2. Isi **Folder ID Google Drive** (ID folder tujuan dari URL `drive.google.com/drive/folders/<FOLDER_ID>`).
3. Isi **OAuth Client ID** dan **OAuth Client Secret**.
4. Klik **Hubungkan Google Drive** → destinasi disimpan otomatis lalu browser diarahkan ke halaman izin Google → login dan klik **Allow/Continue**.
5. Setelah kembali ke GoBackup, status berubah menjadi **Terhubung via OAuth (refresh token tersimpan)**. Klik **Test Koneksi**.

Refresh token disimpan terenkripsi di database. Tombol **Putuskan OAuth** menghapus refresh token dari destinasi.

## Cara B: Service Account (Shared Drive / Workspace)

## 1. Aktifkan Google Drive API

1. Buka [Google Cloud Console](https://console.cloud.google.com/) → buat project baru atau pilih yang ada.
2. Buka **APIs & Services → Library** → cari **Google Drive API** → **Enable**.

## 2. Buat Service Account & key JSON

1. Buka **APIs & Services → Credentials → Create Credentials → Service account**.
2. Beri nama (mis. `gobackup-backup`), buat. Tidak perlu memberi role project.
3. Buka service account tersebut → tab **Keys** → **Add key → Create new key → JSON** → unduh file JSON-nya.
4. Buka file JSON tersebut dan catat nilai `client_email` (format `nama@project.iam.gserviceaccount.com`). Isi file JSON ini akan ditempel utuh ke GoBackup.

## 3. Siapkan folder tujuan & share

1. Di Google Drive, buat folder tujuan (mis. `Backups VPS`).
2. Klik kanan folder → **Share** → tambahkan `client_email` service account di atas dengan akses **Editor**.
3. Salin **Folder ID** dari URL folder saat dibuka:
   ```
   https://drive.google.com/drive/folders/<FOLDER_ID>
   ```
   Bagian `<FOLDER_ID>` adalah ID yang dimasukkan ke form.

> Disarankan memakai **Shared Drive** (jika tersedia) atau akun Google Workspace. Service account tidak memiliki kuota penyimpanan sendiri; mengunggah ke folder My Drive pribadi bisa gagal dengan `storageQuotaExceeded`.

## 4. Isi form destinasi

Di GoBackup → **Destinasi Storage** → **Tambah Destinasi**:

| Field | Nilai |
|---|---|
| Nama | bebas, mis. `Google Drive` |
| Tipe Storage | **Google Drive (Service Account)** |
| Folder ID Google Drive | `<FOLDER_ID>` |
| Service Account JSON | tempel seluruh isi file JSON hasil unduhan |

Simpan → **Test Koneksi**. Tombol Test akan memanggil metadata folder tujuan; jika berhasil, folder ID dan share sudah benar.

## 5. Hubungkan ke job

Buka **Jadwal Backup** → tambah/edit job → centang destinasi Google Drive → simpan → **Run Now**.

## Troubleshooting

| Gejala | Penyebab umum | Solusi |
|---|---|---|
| Upload gagal `storageQuotaExceeded` / `Service Accounts do not have storage quota` | Service account upload ke folder My Drive pribadi | Pakai **Cara A (OAuth)** agar file memakai kuota akun Google kamu, atau pindahkan ke Shared Drive (Workspace) |
| OAuth: `redirect_uri_mismatch` | Redirect URI di Google Cloud Console tidak sama persis dengan yang dipakai | Salin Redirect URI dari form destinasi (tombol Salin) ke **Authorized redirect URIs**, termasuk skema dan port |
| OAuth: `403 access_denied` saat consent | Akun Gmail belum ditambahkan sebagai Test user (status Testing) | Tambahkan email di **OAuth consent screen → Test users**, atau Publish app |
| OAuth: Google tidak mengirim refresh token | Izin aplikasi sudah pernah diberikan tanpa prompt consent | Buka [myaccount.google.com/permissions](https://myaccount.google.com/permissions) → hapus akses aplikasi → klik **Hubungkan Google Drive** lagi |
| OAuth: `invalid_grant` setelah ±7 hari | Aplikasi masih berstatus **Testing** | Publish app di OAuth consent screen agar refresh token tidak kedaluwarsa |
| `File not found` / `404` saat Test | Folder ID salah atau belum di-share ke `client_email` (Service Account) | Salin ulang ID dari URL folder; untuk Service Account, share Editor ke `client_email` |
| `storageQuotaExceeded` saat upload (Service Account) | Service account mengunggah ke folder My Drive pribadi yang tidak punya kuota untuk service account | Pakai **Cara A (OAuth)**, atau pindahkan ke **Shared Drive** (Workspace); aplikasi sudah mengaktifkan `SupportsAllDrives` |
| `insufficientPermissions` / `403` | Share hanya Viewer | Ubah share menjadi **Editor** |
| `invalid_grant` / `oauth2: cannot fetch token` | File JSON rusak/terpotong, atau key sudah dihapus | Tempel ulang JSON utuh, atau buat key JSON baru di service account |
| `API has not been used ... disabled` | Google Drive API belum aktif di project | Aktifkan Google Drive API di project yang sama dengan service account |

## Catatan

- Satu service account bisa dipakai untuk beberapa destinasi selama masing-masing folder sudah di-share ke `client_email` yang sama.
- File di Google Drive dihapus ke trash oleh `Delete`; retensi job menghitung file berdasarkan `name contains <nama-job>-<tipe>-` di folder tujuan.
- Download dan hapus file dari menu **Daftar File** bekerja lewat service account, jadi tidak perlu login Google di browser.
