#!/usr/bin/env bash
set -euo pipefail

APP_NAME="gobackup-web"
INSTALL_DIR="${INSTALL_DIR:-/opt/gobackup-web}"
SERVICE_FILE="/etc/systemd/system/${APP_NAME}.service"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

gen_secret() {
  head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'
}

if [[ "${EUID}" -ne 0 ]]; then
  echo "ERROR: jalankan dengan sudo: sudo bash install.sh"
  exit 1
fi

echo "==> Installing dependencies..."
if command -v apt-get >/dev/null 2>&1; then
  apt-get update -qq
  if ! command -v mysqldump >/dev/null 2>&1 && ! command -v mariadb-dump >/dev/null 2>&1; then
    apt-get install -y default-mysql-client ca-certificates
  fi
fi

echo "==> Creating directory ${INSTALL_DIR}..."
mkdir -p "${INSTALL_DIR}/data/tmp"

if [[ -f "${SCRIPT_DIR}/${APP_NAME}" && -x "${SCRIPT_DIR}/${APP_NAME}" ]]; then
  echo "==> Using pre-built binary ${SCRIPT_DIR}/${APP_NAME}..."
  cp "${SCRIPT_DIR}/${APP_NAME}" "${INSTALL_DIR}/${APP_NAME}"
  chmod +x "${INSTALL_DIR}/${APP_NAME}"
else
  if ! command -v go >/dev/null 2>&1; then
    echo "ERROR: Binary pre-built tidak ditemukan dan Go tidak ada di PATH. Instal Go 1.22+ (https://go.dev/dl/) atau sertakan binary '${APP_NAME}'."
    exit 1
  fi
  echo "==> Building ${APP_NAME}..."
  cd "${SCRIPT_DIR}"
  go mod tidy
  CGO_ENABLED=0 go build -o "${INSTALL_DIR}/${APP_NAME}" .
  chmod +x "${INSTALL_DIR}/${APP_NAME}"
fi

if [[ ! -f "${INSTALL_DIR}/.env" ]]; then
  cp "${SCRIPT_DIR}/.env.example" "${INSTALL_DIR}/.env"
  SESSION_SECRET="$(gen_secret)"
  MASTER_KEY="$(gen_secret)"
  sed -i "s|^SESSION_SECRET=.*|SESSION_SECRET=${SESSION_SECRET}|; s|^MASTER_KEY=.*|MASTER_KEY=${MASTER_KEY}|" "${INSTALL_DIR}/.env"
  chmod 600 "${INSTALL_DIR}/.env"
  echo "==> Dibuat ${INSTALL_DIR}/.env otomatis (SESSION_SECRET & MASTER_KEY acak, buka web panel untuk membuat akun admin pertama)"
else
  echo "==> ${INSTALL_DIR}/.env sudah ada, tidak ditimpa."
fi

echo "==> Installing systemd unit ${SERVICE_FILE}..."
cp "${SCRIPT_DIR}/deploy/${APP_NAME}.service" "${SERVICE_FILE}"
sed -i "s|/opt/gobackup-web|${INSTALL_DIR}|g" "${SERVICE_FILE}"

systemctl daemon-reload
systemctl enable --now "${APP_NAME}"

echo ""
echo "Selesai! Status service:"
systemctl --no-pager --full status "${APP_NAME}" | head -n 12
echo ""
echo "Penting:"
echo "  1. Buka http://<IP_VPS>:7412 di browser untuk membuat akun admin pertama."
echo "  2. (Opsional) Sesuaikan port/MASTER_KEY: nano ${INSTALL_DIR}/.env && systemctl restart ${APP_NAME}"
