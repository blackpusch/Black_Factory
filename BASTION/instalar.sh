#!/bin/bash
# Instala las herramientas de BASTION con versión fija y SHA-256 verificado
# (el que GitHub calcula del archivo publicado), en ~/.blackfactory/bastion/bin.
#
#   BASTION/instalar.sh          instala (o comprueba) las tres herramientas y la base de trivy
#   BASTION/instalar.sh --db     solo actualiza la base de vulnerabilidades de trivy
#
# Las versiones deben coincidir con BastionVersions (pkg/bfcore/bastion.go).
# Solo macOS (x86_64 y arm64). Lo ejecuta la persona, nunca un agente.
set -euo pipefail

DEST="${BF_BASTION_BIN:-$HOME/.blackfactory/bastion/bin}"
CACHE="$DEST/../trivy-cache"
ARCH="$(uname -m)"
[ "$(uname -s)" = Darwin ] || { echo "solo macOS" >&2; exit 1; }

case "$ARCH" in
x86_64)
  GL_URL=https://github.com/gitleaks/gitleaks/releases/download/v8.30.1/gitleaks_8.30.1_darwin_x64.tar.gz
  GL_SHA=dfe101a4db2255fc85120ac7f3d25e4342c3c20cf749f2c20a18081af1952709
  OG_URL=https://github.com/opengrep/opengrep/releases/download/v2.1.0/opengrep_osx_x86
  OG_SHA=4009b6fa5c45e027835b54837eedf7aa5ea7d778c77a9f98f27cfbc463b2a0da
  TV_URL=https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_macOS-64bit.tar.gz
  TV_SHA=80418b41b3371b2013a28d438f6051e0d430ba6619a71efb4bcb423b367fdfd7
  ;;
arm64)
  GL_URL=https://github.com/gitleaks/gitleaks/releases/download/v8.30.1/gitleaks_8.30.1_darwin_arm64.tar.gz
  GL_SHA=b40ab0ae55c505963e365f271a8d3846efbc170aa17f2607f13df610a9aeb6a5
  OG_URL=https://github.com/opengrep/opengrep/releases/download/v2.1.0/opengrep_osx_arm64
  OG_SHA=0beb60121c3f1702c0aee34c0a7ca02599902f16676f54e4a95f317838f19bdd
  TV_URL=https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_macOS-ARM64.tar.gz
  TV_SHA=83a0ed9b360e31c07b9bdfed3dadea01136f83fbe3b7f6f57112b2aa033783c5
  ;;
*) echo "arquitectura no soportada: $ARCH" >&2; exit 1 ;;
esac

mkdir -p "$DEST" "$CACHE"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fetch() { # url sha destino
  echo "descargando $(basename "$1")…"
  curl -fsSL --proto '=https' --tlsv1.2 -o "$3" "$1"
  echo "$2  $3" | shasum -a 256 -c - >/dev/null || { echo "SHA-256 distinto en $1: no se instala" >&2; exit 1; }
}

if [ "${1:-}" != "--db" ]; then
  fetch "$GL_URL" "$GL_SHA" "$TMP/gitleaks.tgz"
  tar -xzf "$TMP/gitleaks.tgz" -C "$TMP" gitleaks
  install -m 0755 "$TMP/gitleaks" "$DEST/gitleaks"

  fetch "$OG_URL" "$OG_SHA" "$TMP/opengrep"
  install -m 0755 "$TMP/opengrep" "$DEST/opengrep"

  fetch "$TV_URL" "$TV_SHA" "$TMP/trivy.tgz"
  tar -xzf "$TMP/trivy.tgz" -C "$TMP" trivy
  install -m 0755 "$TMP/trivy" "$DEST/trivy"
  # Binarios descargados con curl: sin atributo de cuarentena que pare a BF.
  xattr -d com.apple.quarantine "$DEST"/gitleaks "$DEST"/opengrep "$DEST"/trivy 2>/dev/null || true
fi

echo "actualizando la base de vulnerabilidades de trivy…"
"$DEST/trivy" fs --quiet --download-db-only --cache-dir "$CACHE" "$TMP" >/dev/null

echo "BASTION listo en $DEST:"
"$DEST/gitleaks" version
"$DEST/opengrep" --version
"$DEST/trivy" --version | head -1
