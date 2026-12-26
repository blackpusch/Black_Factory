#!/usr/bin/env bash
# IRIS/web/instalar.sh: prepara el entorno del driver web de IRIS.
#
# Lo ejecuta la persona, nunca un agente: descarga software de la red.
#
#   bash IRIS/web/instalar.sh
#
# Crea $HOME/.blackfactory/iris/venv, instala Playwright 1.66.1 y descarga su
# Chromium con --only-shell (basta para trabajar sin ventana). Si esa versión
# ya está instalada y su Chromium arranca, no hace nada. Se puede repetir sin
# riesgo.

set -euo pipefail

VERSION="1.66.1"
ENTORNO="$HOME/.blackfactory/iris/venv"
PY="$ENTORNO/bin/python"

aviso() { printf 'instalar.sh: %s\n' "$*"; }
falla() { printf 'instalar.sh: error: %s\n' "$*" >&2; exit 1; }

if [ ! -t 0 ] && [ "${1:-}" != "--soy-la-persona" ]; then
  falla "lo ejecuta la persona desde una terminal, no un agente (o añade --soy-la-persona)"
fi

version_instalada() {
  "$PY" -c 'import importlib.metadata as m; print(m.version("playwright"))' 2>/dev/null || true
}

chromium_arranca() {
  "$PY" - <<'EOF' >/dev/null 2>&1
from playwright.sync_api import sync_playwright
with sync_playwright() as pw:
    pw.chromium.launch(headless=True).close()
EOF
}

if [ -x "$PY" ] && [ "$(version_instalada)" = "$VERSION" ] && chromium_arranca; then
  aviso "Playwright $VERSION y su Chromium ya están en $ENTORNO; no hay nada que hacer."
  exit 0
fi

if [ ! -x "$PY" ]; then
  BASE="$(command -v python3 || true)"
  [ -n "$BASE" ] || falla "no se encuentra python3"
  "$BASE" -c 'import sys; sys.exit(0 if sys.version_info >= (3, 9) else 1)' \
    || falla "hace falta Python 3.9 o posterior"
  aviso "creando el entorno en $ENTORNO"
  mkdir -p "$(dirname "$ENTORNO")"
  "$BASE" -m venv "$ENTORNO"
fi

if [ "$(version_instalada)" != "$VERSION" ]; then
  aviso "instalando Playwright $VERSION"
  "$PY" -m pip install --disable-pip-version-check "playwright==$VERSION"
fi

aviso "descargando Chromium de Playwright (--only-shell)"
"$PY" -m playwright install --only-shell chromium

chromium_arranca || falla "Chromium sigue sin arrancar; revisa la salida anterior"
aviso "listo: Playwright $VERSION en $ENTORNO"
