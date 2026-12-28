#!/usr/bin/env python3
"""iris_web.py: driver web de IRIS que produce capturas iris-capture/1.

Uso:
    iris_web.py <url o archivo html> <carpeta de salida> --project <nombre>
                --surface <nombre> [--width 1440] [--height 1000] [--scale 1]
                [--storage-state <archivo>] [--timeout 30]

Códigos de salida: 0 capturada, 1 error, 2 uso incorrecto.

Solo captura: no hace clics, no escribe en campos y no envía formularios. Solo
abre archivos locales y direcciones http/https de 127.0.0.1, localhost o
[::1]. Toda petición que no sea GET o HEAD se bloquea y hace fallar la
captura; también un HTTP de 400 o más y una dirección final distinta de la
pedida (por ejemplo, la pantalla de acceso). La ruta y el contenido de
--storage-state nunca salen en la salida, los mensajes ni meta.json. Si algo
falla no hay captura: se escribe en una carpeta temporal junto al destino y
se renombra al final.

Este archivo usa solo la biblioteca estándar; Playwright se importa al abrir
el navegador. Si falta, el programa termina con 1 y remite a
IRIS/web/instalar.sh, que ejecuta la persona (nunca un agente).
"""

from __future__ import annotations

import argparse
import datetime
import json
import math
import os
import re
import shutil
import struct
import sys
import tempfile
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable, List, Optional
from urllib.parse import unquote, urlsplit, urlunsplit
from urllib.request import url2pathname

CONTRATO = "iris-capture/1"
ROLES = frozenset({"button", "textbox", "text", "image", "progress",
                   "container", "region", "graphic"})
LOOPBACK = frozenset({"127.0.0.1", "localhost", "::1"})
ARCHIVOS = ("screen.png", "tree.json", "meta.json")
MAX_TEXTO = 200
INSTALADOR = "IRIS/web/instalar.sh"
PNG_FIRMA = b"\x89PNG\r\n\x1a\n"


class ErrorCaptura(Exception):
    """Error que impide entregar la captura (código de salida 1)."""


@dataclass
class Opciones:
    """Lo que necesita el navegador para capturar una página."""
    url: str
    width: int
    height: int
    scale: float
    timeout: float
    storage_state: Optional[str] = None


@dataclass
class Resultado:
    """Lo que devuelve el navegador: imagen PNG y nodos en px CSS."""
    png: bytes
    nodos: List[dict]
    version: str = ""
    extra: dict = field(default_factory=dict)


# --------------------------------------------------------------------------
# Argumentos


class _Analizador(argparse.ArgumentParser):
    def error(self, message):  # uso incorrecto: código 2
        self.print_usage(sys.stderr)
        self.exit(2, f"{self.prog}: uso incorrecto: {message}\n")


def _crear_analizador() -> argparse.ArgumentParser:
    p = _Analizador(
        prog="iris_web.py",
        description="Captura una página web local con el contrato iris-capture/1.",
    )
    p.add_argument("objetivo", metavar="url-o-archivo",
                   help="archivo html local o dirección http/https de loopback")
    p.add_argument("salida", metavar="carpeta-de-salida",
                   help="carpeta de la captura; no debe existir")
    p.add_argument("--project", required=True, help="nombre del proyecto")
    p.add_argument("--surface", required=True, help="nombre de la pantalla")
    p.add_argument("--width", type=int, default=1440, help="ancho de la ventana en px CSS")
    p.add_argument("--height", type=int, default=1000, help="alto de la ventana en px CSS")
    p.add_argument("--scale", type=float, default=1.0, help="factor de escala del dispositivo")
    p.add_argument("--storage-state", dest="storage_state", default=None,
                   help="archivo de sesión de Playwright (ni su ruta ni su contenido salen)")
    p.add_argument("--timeout", type=float, default=30.0, help="tiempo límite en segundos")
    return p


def analizar_argumentos(argv: Optional[List[str]] = None) -> argparse.Namespace:
    """Analiza argv. Un uso incorrecto sale con SystemExit(2)."""
    p = _crear_analizador()
    a = p.parse_args(argv)
    if not a.project.strip():
        p.error("--project no puede estar vacío")
    if not a.surface.strip():
        p.error("--surface no puede estar vacío")
    if not 1 <= a.width <= 16384:
        p.error("--width debe estar entre 1 y 16384")
    if not 1 <= a.height <= 16384:
        p.error("--height debe estar entre 1 y 16384")
    if not (math.isfinite(a.scale) and 0 < a.scale <= 8):
        p.error("--scale debe ser mayor que 0 y como mucho 8")
    if not (math.isfinite(a.timeout) and a.timeout > 0):
        p.error("--timeout debe ser mayor que 0")
    if a.storage_state is not None and not a.storage_state:
        p.error("--storage-state no puede estar vacío")
    return a


# --------------------------------------------------------------------------
# Direcciones


def sin_parametros(url: str) -> str:
    """Devuelve la dirección sin usuario, consulta ni fragmento (para mensajes)."""
    try:
        p = urlsplit(url)
        host = p.hostname or ""
        puerto = p.port
    except ValueError:
        return "<dirección no válida>"
    if ":" in host:
        host = f"[{host}]"
    netloc = host if puerto is None else f"{host}:{puerto}"
    return urlunsplit((p.scheme.lower(), netloc, p.path, "", ""))


def url_admitida(url: str) -> bool:
    """True si la dirección es un archivo local o http/https de loopback.

    Sirve tanto para la dirección pedida como para la final tras una
    redirección.
    """
    try:
        p = urlsplit(url)
        host = p.hostname
        p.port  # valida el puerto
    except ValueError:
        return False
    esquema = p.scheme.lower()
    if esquema == "file":
        return p.netloc in ("", "localhost")
    if esquema not in ("http", "https"):
        return False
    return host in LOOPBACK


_MOTIVO = "solo se admiten archivos locales y http/https de 127.0.0.1, localhost o [::1]"


def direccion_admitida(objetivo: str) -> str:
    """Convierte el objetivo en la dirección que se abrirá, o lanza ErrorCaptura.

    Se comprueba antes de abrir el navegador.
    """
    try:
        esquema = urlsplit(objetivo).scheme.lower()
    except ValueError:
        raise ErrorCaptura(f"dirección no admitida: <no válida> ({_MOTIVO})")
    if esquema in ("http", "https"):
        if not url_admitida(objetivo):
            raise ErrorCaptura(f"dirección no admitida: {sin_parametros(objetivo)} ({_MOTIVO})")
        return objetivo
    if esquema == "file":
        p = urlsplit(objetivo)
        if p.netloc not in ("", "localhost"):
            raise ErrorCaptura(f"dirección no admitida: {sin_parametros(objetivo)} ({_MOTIVO})")
        ruta = url2pathname(p.path)
        if not os.path.isfile(ruta):
            raise ErrorCaptura(f"el archivo no existe o no es un archivo: {ruta}")
        return Path(ruta).resolve().as_uri()
    if os.path.isfile(objetivo):
        return Path(objetivo).resolve().as_uri()
    if esquema and len(esquema) > 1:
        raise ErrorCaptura(f"dirección no admitida: {sin_parametros(objetivo)} ({_MOTIVO})")
    raise ErrorCaptura(f"el archivo no existe o no es un archivo: {objetivo}")


def _normalizar(url: str):
    """Forma comparable de una dirección: sin fragmento, esquema y host en
    minúsculas, sin puerto por defecto y con la ruta descodificada."""
    try:
        p = urlsplit(url)
        host = (p.hostname or "").lower()
        puerto = p.port
    except ValueError:
        return url
    esquema = p.scheme.lower()
    if (esquema, puerto) in (("http", 80), ("https", 443)):
        puerto = None
    if esquema == "file":
        host = ""  # file://localhost/x y file:///x son el mismo archivo
    return (esquema, host, puerto, unquote(p.path) or "/", p.query)


def misma_direccion(a: str, b: str) -> bool:
    """True si a y b son la misma dirección (sin contar el fragmento)."""
    return _normalizar(a) == _normalizar(b)


def comprobar_destino_final(pedida: str, final: str) -> None:
    """Error si la página terminó en otra dirección (redirección), nombrando
    ambas sin parámetros: así no se captura por error la pantalla de acceso."""
    if not url_admitida(final):
        raise ErrorCaptura(
            f"la página redirigió a una dirección no admitida: pedida {sin_parametros(pedida)}, "
            f"final {sin_parametros(final)} ({_MOTIVO})")
    if not misma_direccion(pedida, final):
        raise ErrorCaptura(
            f"la dirección final es distinta de la pedida (¿pantalla de acceso?): pedida "
            f"{sin_parametros(pedida)}, final {sin_parametros(final)}")


def comprobar_estado_http(url: str, estado) -> None:
    """Error si la respuesta principal es un HTTP de 400 o más."""
    if isinstance(estado, int) and estado >= 400:
        raise ErrorCaptura(f"la página respondió HTTP {estado}: {sin_parametros(url)}")


METODOS_ADMITIDOS = frozenset({"GET", "HEAD"})


def mensaje_bloqueo(metodo: str, url: str) -> str:
    """Mensaje de una petición bloqueada: método y ruta sin parámetros."""
    return (f"petición bloqueada (solo se admiten GET y HEAD): "
            f"{metodo.upper()} {sin_parametros(url)}")


# --------------------------------------------------------------------------
# Paso a píxeles de screen.png


def _redondear(v: float) -> int:
    return int(math.floor(v + 0.5))


def _numero(v) -> bool:
    return isinstance(v, (int, float)) and not isinstance(v, bool) and math.isfinite(v)


def a_pixeles(nodos: List[dict], scale: float, ancho: int, alto: int) -> List[dict]:
    """Pasa cajas [x, y, w, h] y font_px de px CSS a px enteros de screen.png.

    Los bordes se escalan y redondean por separado, así dos cajas que se tocan
    siguen tocándose. Las cajas se recortan a la pantalla. Un nodo que queda
    sin área no se emite y sus hijos pasan a colgar del ancestro emitido más
    cercano.
    """
    if not (_numero(scale) and scale > 0):
        raise ErrorCaptura(f"escala no válida: {scale!r}")
    vistos = set()
    padre_de = {}
    for n in nodos:
        nid = n.get("id")
        if not isinstance(nid, str) or not nid or nid in vistos:
            raise ErrorCaptura(f"id vacío o repetido en el árbol: {nid!r}")
        vistos.add(nid)
        if n.get("role") not in ROLES:
            raise ErrorCaptura(f"{nid}: rol {n.get('role')!r} fuera del vocabulario")
        caja = n.get("box")
        if not (isinstance(caja, (list, tuple)) and len(caja) == 4 and all(_numero(c) for c in caja)):
            raise ErrorCaptura(f"{nid}: caja no válida {caja!r}")
        padre = n.get("parent")
        if padre is not None and not isinstance(padre, str):
            raise ErrorCaptura(f"{nid}: parent no válido {padre!r}")
        padre_de[nid] = padre

    salida = []
    descartados = set()
    convertidos = {}
    for n in nodos:
        x, y, w, h = (float(c) for c in n["box"])
        x0 = min(max(_redondear(x * scale), 0), ancho)
        y0 = min(max(_redondear(y * scale), 0), alto)
        x1 = min(max(_redondear((x + w) * scale), 0), ancho)
        y1 = min(max(_redondear((y + h) * scale), 0), alto)
        if x1 - x0 <= 0 or y1 - y0 <= 0:
            descartados.add(n["id"])
            continue
        m = {"id": n["id"], "parent": n.get("parent"), "role": n["role"]}
        if isinstance(n.get("native"), str) and n["native"]:
            m["native"] = n["native"]
        m["box"] = [x0, y0, x1 - x0, y1 - y0]
        orden = n.get("order", len(salida))
        if not _numero(orden):
            raise ErrorCaptura(f"{n['id']}: order no válido {orden!r}")
        m["order"] = int(orden)
        texto = n.get("text")
        if isinstance(texto, str) and texto:
            m["text"] = texto[:MAX_TEXTO]
        fuente = n.get("font_px")
        if _numero(fuente) and fuente > 0:
            m["font_px"] = max(1, _redondear(fuente * scale))
        convertidos[n["id"]] = m
        salida.append(m)

    for m in salida:
        pid = m["parent"]
        pasos = set()
        while pid is not None and (pid in descartados or pid not in convertidos):
            if pid in pasos or pid not in padre_de:
                pid = None
                break
            pasos.add(pid)
            pid = padre_de[pid]
        m["parent"] = pid
    return salida


# --------------------------------------------------------------------------
# meta.json y PNG


def _escala_json(scale: float):
    return int(scale) if float(scale).is_integer() else scale


def construir_meta(project: str, surface: str, width: int, height: int, scale: float,
                   pantalla_ancho: int, pantalla_alto: int, version: str = "",
                   captured_at: Optional[str] = None) -> dict:
    """meta.json del contrato. No lleva la dirección ni la ruta de sesión."""
    if captured_at is None:
        captured_at = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return {
        "contract": CONTRATO,
        "driver": {"kind": "web", "version": version, "mode": "capture-only"},
        "project": project,
        "surface": surface,
        "screen": {"width": pantalla_ancho, "height": pantalla_alto},
        "base": {"width": width, "height": height},
        "scale": _escala_json(scale),
        "units": "screen_px",
        "captured_at": captured_at,
    }


def medir_png(datos: bytes):
    """Devuelve (ancho, alto) de una imagen PNG, o lanza ErrorCaptura."""
    if not isinstance(datos, (bytes, bytearray)) or len(datos) < 24 \
            or datos[:8] != PNG_FIRMA or datos[12:16] != b"IHDR":
        raise ErrorCaptura("la imagen capturada no es un PNG válido")
    ancho, alto = struct.unpack(">II", bytes(datos[16:24]))
    if ancho <= 0 or alto <= 0:
        raise ErrorCaptura("la imagen capturada está vacía")
    return ancho, alto


def _escribir_json(ruta: str, valor) -> None:
    with open(ruta, "w", encoding="utf-8") as f:
        json.dump(valor, f, ensure_ascii=False)
        f.write("\n")


# --------------------------------------------------------------------------
# Escritura atómica


def comprobar_destino(salida: str) -> str:
    """Devuelve la ruta absoluta del destino; error si existe o falta su padre."""
    destino = os.path.abspath(salida)
    if os.path.lexists(destino):
        raise ErrorCaptura(f"el destino ya existe y no se toca: {destino}")
    padre = os.path.dirname(destino)
    if not os.path.isdir(padre):
        raise ErrorCaptura(f"no existe la carpeta que contendría el destino: {padre}")
    return destino


def escribir_captura(salida: str, producir: Callable[[str], None]) -> str:
    """Crea una carpeta temporal junto al destino, llama a producir(tmp) y la
    renombra al destino. Ante cualquier error borra la temporal y no deja
    nada. Un destino existente es un error y no se toca.
    """
    destino = comprobar_destino(salida)
    padre, nombre = os.path.split(destino)
    tmp = tempfile.mkdtemp(prefix=f".{nombre}.iris-tmp-", dir=padre)
    try:
        producir(tmp)
        for a in ARCHIVOS:
            if not os.path.isfile(os.path.join(tmp, a)):
                raise ErrorCaptura(f"falta {a} en la captura")
        if os.path.lexists(destino):
            raise ErrorCaptura(f"el destino ya existe y no se toca: {destino}")
        os.rename(tmp, destino)
    except BaseException:
        shutil.rmtree(tmp, ignore_errors=True)
        raise
    return destino


# --------------------------------------------------------------------------
# Navegador


def cargar_playwright():
    """Importa Playwright o lanza ErrorCaptura remitiendo al instalador."""
    try:
        from playwright.sync_api import sync_playwright  # noqa: WPS433
    except ImportError:
        raise ErrorCaptura(
            "falta Playwright en este Python; la persona debe ejecutar "
            f"{INSTALADOR} (no lo ejecuta un agente) y repetir con "
            "$HOME/.blackfactory/iris/venv/bin/python") from None
    return sync_playwright


RECOLECTOR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "recolector.js")

# Movimiento quieto y cursor de texto oculto antes de capturar.
_ESTILO_QUIETO = """
*, *::before, *::after {
  transition: none !important;
  caret-color: transparent !important;
  scroll-behavior: auto !important;
}
"""

# Las animaciones finitas se llevan a su estado final y las infinitas se
# cancelan (como hace Playwright con animations="disabled" en la imagen), así
# el árbol y la imagen ven el mismo estado.
_DETENER_ANIMACIONES = """() => {
  for (const a of document.getAnimations()) {
    try {
      const fin = a.effect ? a.effect.getComputedTiming().endTime : Infinity;
      if (Number.isFinite(fin)) a.finish(); else a.cancel();
    } catch (e) { try { a.cancel(); } catch (e2) {} }
  }
}"""

_FUENTES = "() => document.fonts ? document.fonts.ready.then(() => document.fonts.status) : 'loaded'"


def leer_recolector() -> str:
    try:
        with open(RECOLECTOR, encoding="utf-8") as f:
            return f.read().strip()
    except OSError:
        raise ErrorCaptura("no se encuentra IRIS/web/recolector.js junto a iris_web.py") from None


def _version_playwright() -> str:
    try:
        from importlib.metadata import version
        return version("playwright")
    except Exception:  # noqa: BLE001
        return "?"


_URL_EN_TEXTO = re.compile(r"[A-Za-z][A-Za-z0-9+.-]*://[^\s'\"<>]+")


def _linea(e: BaseException, opciones: Opciones) -> str:
    """Primera línea de un error de Playwright, con toda dirección sin parámetros."""
    linea = (str(e).strip().splitlines() or [type(e).__name__])[0]
    linea = linea.replace(opciones.url, sin_parametros(opciones.url))
    return _URL_EN_TEXTO.sub(lambda m: sin_parametros(m.group(0)), linea)


class Guardia:
    """Protecciones de red de una captura.

    Toda petición http/https que no sea GET o HEAD se aborta y se anota; una
    navegación del marco principal a una dirección no admitida también. Los
    recursos secundarios GET de otros dominios (fuentes, hojas de estilo) sí se
    cargan. comprobar() convierte lo anotado y la dirección final en error.
    """

    def __init__(self, opciones: Opciones):
        self.opciones = opciones
        self.bloqueos: List[str] = []
        self.page = None

    @staticmethod
    def interceptar(url: str) -> bool:
        return url.lower().startswith(("http://", "https://"))

    def _marco_principal(self, peticion) -> bool:
        try:
            return peticion.frame.parent_frame is None
        except Exception:  # noqa: BLE001 - p. ej. peticiones de un worker
            return False

    def manejar(self, route) -> None:
        peticion = route.request
        motivo = None
        if peticion.method.upper() not in METODOS_ADMITIDOS:
            motivo = mensaje_bloqueo(peticion.method, peticion.url)
        elif (peticion.is_navigation_request() and self._marco_principal(peticion)
              and not url_admitida(peticion.url)):
            motivo = (f"la página intentó ir a una dirección no admitida: pedida "
                      f"{sin_parametros(self.opciones.url)}, final "
                      f"{sin_parametros(peticion.url)} ({_MOTIVO})")
        try:
            if motivo is not None:
                self.bloqueos.append(motivo)
                route.abort("blockedbyclient")
            else:
                route.continue_()
        except Exception:  # noqa: BLE001 - la página pudo cerrarse entretanto
            pass

    def comprobar(self, al_abrir: bool = False) -> None:
        """Error por una petición bloqueada o por la dirección final.

        Con `al_abrir` (tras un fallo de page.goto), una página que sigue en
        about:blank no llegó a navegar: no es una redirección y el error de la
        apertura explica mejor lo ocurrido.
        """
        if self.bloqueos:
            raise ErrorCaptura(self.bloqueos[0])
        if self.page is not None:
            if al_abrir and self.page.url == "about:blank":
                return
            comprobar_destino_final(self.opciones.url, self.page.url)


def _ms(limite: float) -> float:
    return max(1.0, (limite - time.monotonic()) * 1000.0)


# El estilo se aplica con una hoja construida (CSSStyleSheet) que se añade a
# las que ya tenga la página en document.adoptedStyleSheets, sin sustituirlas.
# Así no hace falta desactivar la CSP de la página: una etiqueta <style> la
# bloquearía una política como default-src 'none'. Devuelve "" si la hoja
# quedó aplicada y, si no, el motivo.
_APLICAR_ESTILO = """(css) => {
  if (typeof CSSStyleSheet !== 'function' || !('adoptedStyleSheets' in document)) {
    return 'el navegador no admite hojas construidas';
  }
  try {
    const hoja = new CSSStyleSheet();
    hoja.replaceSync(css);
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, hoja];
    if (!Array.prototype.includes.call(document.adoptedStyleSheets, hoja)) {
      return 'la hoja no quedó en document.adoptedStyleSheets';
    }
  } catch (e) {
    return String((e && e.message) || e || 'error desconocido');
  }
  return '';
}"""


def preparar_pagina(page) -> None:
    """Transiciones quietas, cursor de texto oculto y fuentes cargadas. El
    movimiento reducido va en el contexto y las animaciones se detienen antes
    de cada recogida.

    Si el estilo no se puede aplicar, la captura falla: nunca se desactiva la
    CSP de la página para conseguirlo.
    """
    fallo = page.evaluate(_APLICAR_ESTILO, _ESTILO_QUIETO)
    if fallo != "":
        motivo = (str(fallo).strip().splitlines() or ["sin motivo"])[0]
        raise ErrorCaptura(
            "no se pudo aplicar el estilo de captura con una hoja construida "
            f"(CSSStyleSheet en document.adoptedStyleSheets): {motivo}; "
            "la CSP de la página no se desactiva")
    page.evaluate(_FUENTES)


PAUSA_REINTENTO = 0.25   # s entre dos intentos de recoger el árbol
MARGEN_INTENTO = 0.5     # s mínimos que necesita un intento completo


def mensaje_inestable(timeout: float) -> str:
    return (f"el árbol no se estabilizó en {timeout:g} s "
            "(cambia entre antes y después de la imagen)")


def recoger_estable(page, fuente: str, limite: float, timeout: float, guardia,
                    error_pw=Exception, reloj: Callable[[], float] = time.monotonic):
    """Recoge el árbol antes y después de la imagen hasta que coincidan.

    Devuelve (png, nodos). Si el árbol sigue cambiando al llegar a `limite`
    (instante de `reloj`), el error es siempre «el árbol no se estabilizó»:
    no se empieza un intento sin margen para terminarlo, y un fallo de
    Playwright (p. ej. su tiempo agotado) tras una inestabilidad ya observada
    se informa como esa inestabilidad y no como un error genérico.
    """
    arg = {"maxTexto": MAX_TEXTO}
    inestable = False

    def restante_ms() -> float:
        return max(1.0, (limite - reloj()) * 1000.0)

    while True:
        if inestable and reloj() >= limite:
            raise ErrorCaptura(mensaje_inestable(timeout))
        try:
            page.evaluate(_DETENER_ANIMACIONES)
            antes = page.evaluate(fuente, arg)
            png = page.screenshot(type="png", full_page=False, animations="disabled",
                                  caret="hide", scale="device", timeout=restante_ms())
            despues = page.evaluate(fuente, arg)
        except error_pw:
            if guardia is not None:
                guardia.comprobar()  # una petición bloqueada explica mejor
            if inestable:
                raise ErrorCaptura(mensaje_inestable(timeout)) from None
            raise
        if guardia is not None:
            guardia.comprobar()
        if antes == despues:
            return png, despues
        inestable = True
        if limite - reloj() < PAUSA_REINTENTO + MARGEN_INTENTO:
            raise ErrorCaptura(mensaje_inestable(timeout))
        page.wait_for_timeout(PAUSA_REINTENTO * 1000.0)


def capturar_con_navegador(opciones: Opciones) -> Resultado:
    """Abre la página con Chromium sin ventana y con perfil vacío, la prepara y
    devuelve la imagen de la ventana visible y los nodos en px CSS.

    El árbol se recoge antes y después de la imagen; si difieren se repite
    hasta el tiempo límite, y después es un error.
    """
    sync_playwright = cargar_playwright()
    fuente = leer_recolector()
    limite = time.monotonic() + opciones.timeout
    from playwright.sync_api import Error as ErrorPW  # noqa: WPS433

    with sync_playwright() as pw:
        try:
            # launch() usa un perfil temporal vacío; cada contexto empieza sin
            # cookies ni almacenamiento salvo el --storage-state recibido.
            navegador = pw.chromium.launch(headless=True, timeout=_ms(limite))
        except ErrorPW as e:
            raise ErrorCaptura(
                f"no se pudo abrir Chromium ({_linea(e, opciones)}); la persona debe "
                f"ejecutar {INSTALADOR} (no lo ejecuta un agente)") from None
        try:
            ctx_opciones = dict(
                viewport={"width": opciones.width, "height": opciones.height},
                screen={"width": opciones.width, "height": opciones.height},
                device_scale_factor=opciones.scale,
                reduced_motion="reduce",
                accept_downloads=False,
                service_workers="block",
            )
            if opciones.storage_state:
                ctx_opciones["storage_state"] = opciones.storage_state
            try:
                contexto = navegador.new_context(**ctx_opciones)
            except ErrorPW:
                raise ErrorCaptura("no se pudo cargar el archivo de sesión (--storage-state)") from None
            guardia = Guardia(opciones)
            contexto.route(guardia.interceptar, guardia.manejar)
            page = contexto.new_page()
            guardia.page = page
            page.set_default_timeout(_ms(limite))
            try:
                respuesta = page.goto(opciones.url, wait_until="load", timeout=_ms(limite))
            except ErrorPW as e:
                guardia.comprobar(al_abrir=True)
                raise ErrorCaptura(f"no se pudo abrir {sin_parametros(opciones.url)}: "
                                   f"{_linea(e, opciones)}") from None
            guardia.comprobar()
            if respuesta is not None:
                comprobar_estado_http(page.url, respuesta.status)
            try:
                page.wait_for_load_state("networkidle", timeout=min(_ms(limite), 5000.0))
            except ErrorPW:
                pass  # la estabilidad del árbol decide
            guardia.comprobar()
            try:
                preparar_pagina(page)
                png, despues = recoger_estable(page, fuente, limite, opciones.timeout,
                                               guardia, ErrorPW)
            except ErrorPW as e:
                guardia.comprobar()  # una petición bloqueada o una redirección explica mejor
                raise ErrorCaptura(f"fallo al capturar: {_linea(e, opciones)}") from None
            guardia.comprobar()
            if not isinstance(despues, list):
                raise ErrorCaptura("el recolector no devolvió una lista de nodos")
            version = f"playwright {_version_playwright()}; chromium {navegador.version}"
            return Resultado(png=png, nodos=despues, version=version)
        finally:
            try:
                navegador.close()
            except ErrorPW:
                pass


# --------------------------------------------------------------------------
# Programa


def secretos_de_sesion(ruta: str) -> List[str]:
    """Ruta y valores del archivo de sesión que nunca deben salir en un mensaje.

    Los valores muy cortos no se cuentan, para no desfigurar los mensajes.
    """
    secretos = [ruta, os.path.abspath(ruta)]
    try:
        secretos.append(os.path.realpath(ruta))
        with open(ruta, encoding="utf-8") as f:
            crudo = f.read()
    except (OSError, UnicodeDecodeError):
        return secretos
    secretos.append(crudo.strip())
    try:
        datos = json.loads(crudo)
    except ValueError:
        return secretos
    valores = []
    if isinstance(datos, dict):
        for c in datos.get("cookies") or []:
            if isinstance(c, dict):
                valores.append(c.get("value"))
        for o in datos.get("origins") or []:
            if isinstance(o, dict):
                for par in o.get("localStorage") or []:
                    if isinstance(par, dict):
                        valores.append(par.get("value"))
    secretos += [v for v in valores if isinstance(v, str) and len(v) >= 4]
    return secretos


def _avisar(mensaje: str, secretos: List[str]) -> None:
    for s in sorted({s for s in secretos if s}, key=len, reverse=True):
        mensaje = mensaje.replace(s, "<sesión>")
    print(f"iris_web.py: error: {mensaje}", file=sys.stderr)


def main(argv: Optional[List[str]] = None,
         capturar: Optional[Callable[[Opciones], Resultado]] = None) -> int:
    try:
        args = analizar_argumentos(argv)
    except SystemExit as e:
        return e.code if isinstance(e.code, int) else 2

    secretos: List[str] = []
    if args.storage_state:
        secretos = secretos_de_sesion(args.storage_state)
    try:
        url = direccion_admitida(args.objetivo)
        comprobar_destino(args.salida)
        if args.storage_state is not None and not os.path.isfile(args.storage_state):
            raise ErrorCaptura("el archivo de sesión (--storage-state) no existe o no es un archivo")
        opciones = Opciones(url=url, width=args.width, height=args.height,
                            scale=args.scale, timeout=args.timeout,
                            storage_state=args.storage_state)
        navegador = capturar or capturar_con_navegador
        total = {}

        def producir(tmp: str) -> None:
            r = navegador(opciones)
            ancho, alto = medir_png(r.png)
            esperado_w = _redondear(args.width * args.scale)
            esperado_h = _redondear(args.height * args.scale)
            if abs(ancho - esperado_w) > 1 or abs(alto - esperado_h) > 1:
                raise ErrorCaptura(f"screen.png mide {ancho}x{alto} y se esperaba "
                                   f"{esperado_w}x{esperado_h}")
            nodos = a_pixeles(r.nodos, args.scale, ancho, alto)
            if not nodos:
                raise ErrorCaptura("el árbol no tiene nodos visibles")
            meta = construir_meta(args.project, args.surface, args.width, args.height,
                                  args.scale, ancho, alto, r.version)
            with open(os.path.join(tmp, "screen.png"), "wb") as f:
                f.write(r.png)
            _escribir_json(os.path.join(tmp, "tree.json"), {"contract": CONTRATO, "nodes": nodos})
            _escribir_json(os.path.join(tmp, "meta.json"), meta)
            total["nodos"] = len(nodos)

        destino = escribir_captura(args.salida, producir)
    except ErrorCaptura as e:
        _avisar(str(e), secretos)
        return 1
    except Exception as e:  # noqa: BLE001 - nunca una captura a medias
        linea = (str(e).strip().splitlines() or [""])[0]
        _avisar(f"error inesperado ({type(e).__name__}): {linea}", secretos)
        return 1
    print(f"capturada: {destino} ({total.get('nodos', 0)} nodos)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
