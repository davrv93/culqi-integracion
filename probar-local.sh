#!/usr/bin/env bash
# Prueba el pago con Culqi en local, sin tocar el LMS real ni producción.
#   ./probar-local.sh          → http://127.0.0.1:18978/   (Ctrl+C para detener)
# Llaves de prueba en ~/.config/culqi/test.env (CULQI_PUBLIC_KEY=pk_test_…, CULQI_SECRET_KEY=sk_test_…): no se imprimen.
# El LMS es un simulador (local/lms_falso.py, puerto 18979) que contesta como POST /api/v1/interno/inscripcion.
# Datos de prueba de Culqi: tarjeta 4111 1111 1111 1111 (cualquier fecha futura y CVV), 3DS 4456 5300 0000 1005
# 07/30 CVV 111 con el correo review@culqi.com, Yape 900 000 001 con cualquier código de 6 dígitos.
set -euo pipefail
cd "$(dirname "$0")"
LLAVES="${CULQI_LLAVES:-$HOME/.config/culqi/test.env}"
[ -r "$LLAVES" ] || { echo "Faltan las llaves de prueba en $LLAVES"; exit 1; }
DATOS="$(mktemp -d)"
go build -o "$DATOS/inscripcion-web" .
python3 local/lms_falso.py & LMS=$!
trap 'kill $LMS 2>/dev/null; rm -rf "$DATOS"' EXIT
set -a; . "$LLAVES"; set +a
echo "Abre http://127.0.0.1:18978/  (Ctrl+C para detener)"
DATOS="$DATOS" ADMIN_CLAVE="admin-local-$(openssl rand -hex 8)" LMS_INTERNO_CLAVE="$(openssl rand -hex 20)" \
  LMS_URL=http://127.0.0.1:18979 PORT=18978 ORIGENES=http://127.0.0.1:18978 "$DATOS/inscripcion-web"
