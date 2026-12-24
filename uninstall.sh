#!/usr/bin/env bash
set -euo pipefail

APP_NAME="gobackup-web"
INSTALL_DIR="${INSTALL_DIR:-/opt/gobackup-web}"
SERVICE_FILE="/etc/systemd/system/${APP_NAME}.service"
PURGE=0

if [[ "${1:-}" == "--purge" ]]; then
  PURGE=1
fi

if [[ "${EUID}" -ne 0 ]]; then
  echo "ERROR: jalankan dengan sudo: sudo bash uninstall.sh [--purge]"
  exit 1
fi

echo "==> Stopping & disabling ${APP_NAME}..."
systemctl stop "${APP_NAME}" 2>/dev/null || true
systemctl disable "${APP_NAME}" 2>/dev/null || true

if [[ -f "${SERVICE_FILE}" ]]; then
  rm -f "${SERVICE_FILE}"
  systemctl daemon-reload
  echo "==> Removed ${SERVICE_FILE}"
fi

if [[ -f "${INSTALL_DIR}/${APP_NAME}" ]]; then
  rm -f "${INSTALL_DIR}/${APP_NAME}"
  echo "==> Removed binary ${INSTALL_DIR}/${APP_NAME}"
fi

if [[ "${PURGE}" -eq 1 ]]; then
  rm -rf "${INSTALL_DIR}"
  echo "==> Purge: seluruh ${INSTALL_DIR} (termasuk data & .env) dihapus."
else
  echo "==> Data & konfigurasi di ${INSTALL_DIR} tetap disimpan."
  echo "    Untuk hapus total, jalankan: sudo bash uninstall.sh --purge"
fi

echo "Uninstall selesai."
