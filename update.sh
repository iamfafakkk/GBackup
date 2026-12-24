#!/usr/bin/env bash
set -euo pipefail

APP_NAME="gobackup-web"
INSTALL_DIR="${INSTALL_DIR:-/opt/gobackup-web}"
SERVICE_FILE="/etc/systemd/system/${APP_NAME}.service"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if [[ "${EUID}" -ne 0 ]]; then
  echo "ERROR: jalankan dengan sudo: sudo bash update.sh"
  exit 1
fi

cd "${SCRIPT_DIR}"
if [[ -d ".git" ]]; then
  echo "==> Pulling latest changes from git..."
  git pull --ff-only
fi

TMP_BIN="$(mktemp /tmp/${APP_NAME}.XXXXXX)"
if [[ -f "${SCRIPT_DIR}/${APP_NAME}" && -x "${SCRIPT_DIR}/${APP_NAME}" ]]; then
  echo "==> Using pre-built binary ${SCRIPT_DIR}/${APP_NAME}..."
  cp "${SCRIPT_DIR}/${APP_NAME}" "${TMP_BIN}"
  chmod +x "${TMP_BIN}"
else
  if ! command -v go >/dev/null 2>&1; then
    rm -f "${TMP_BIN}"
    echo "ERROR: Binary pre-built tidak ditemukan dan Go tidak ada di PATH."
    exit 1
  fi
  echo "==> Building new binary..."
  go mod tidy
  CGO_ENABLED=0 go build -o "${TMP_BIN}" .
  chmod +x "${TMP_BIN}"
fi

echo "==> Stopping ${APP_NAME}..."
systemctl stop "${APP_NAME}" || true

echo "==> Replacing binary (data & .env tetap aman)..."
mv "${TMP_BIN}" "${INSTALL_DIR}/${APP_NAME}"

if [[ -f "${SCRIPT_DIR}/deploy/${APP_NAME}.service" && -f "${SERVICE_FILE}" ]]; then
  cp "${SCRIPT_DIR}/deploy/${APP_NAME}.service" "${SERVICE_FILE}"
  sed -i "s|/opt/gobackup-web|${INSTALL_DIR}|g" "${SERVICE_FILE}"
  systemctl daemon-reload
fi

echo "==> Starting ${APP_NAME}..."
systemctl start "${APP_NAME}"
systemctl --no-pager --full status "${APP_NAME}" | head -n 12
echo ""
echo "Update selesai!"
