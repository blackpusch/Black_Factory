"""Pruebas de iris_web.py con unittest de la biblioteca estándar.

Las páginas y datos de ejemplo son inventados y se escriben en una carpeta
temporal. SinNavegador no abre ningún navegador ni usa la red.

    "$HOME/.blackfactory/iris/venv/bin/python" -B -m unittest discover \
        -s IRIS/web -p "test_*.py" -k SinNavegador
"""

import contextlib
import http.server
import io
import json
import os
import struct
import subprocess
import sys
import tempfile
import threading
import types
import unittest
import zlib
from unittest import mock
from urllib.parse import urlsplit

AQUI = os.path.dirname(os.path.abspath(__file__))
if AQUI not in sys.path:
    sys.path.insert(0, AQUI)

import iris_web  # noqa: E402


def png(ancho, alto):
    """PNG RGB blanco de ancho x alto, hecho con zlib."""
    def trozo(tipo, datos):
        return (struct.pack(">I", len(datos)) + tipo + datos
                + struct.pack(">I", zlib.crc32(tipo + datos) & 0xFFFFFFFF))
    fila = b"\x00" + b"\xff\xff\xff" * ancho
    return (iris_web.PNG_FIRMA
            + trozo(b"IHDR", struct.pack(">IIBBBBB", ancho, alto, 8, 2, 0, 0, 0))
            + trozo(b"IDAT", zlib.compress(fila * alto))
            + trozo(b"IEND", b""))


NODOS_CSS = [
    {"id": "body", "parent": None, "role": "container", "native": "body",
     "box": [0, 0, 40, 30], "order": 0},
    {"id": "body/h1", "parent": "body", "role": "text", "native": "h1",
     "box": [2.4, 3.5, 10.2, 5.6], "order": 1, "text": "Hola", "font_px": 13.5},
    {"id": "body/button", "parent": "body", "role": "button", "native": "button",
     "box": [20, 10, 10, 8], "order": 2, "text": "Enviar", "font_px": 12},
]


class Falso:
    """Navegador falso: devuelve un PNG del tamaño pedido y nodos fijos."""

    def __init__(self, nodos=None, error=None, tam=None):
        self.nodos = NODOS_CSS if nodos is None else nodos
        self.error = error
        self.tam = tam
        self.llamadas = []

    def __call__(self, opciones):
        self.llamadas.append(opciones)
        if self.error is not None:
            raise self.error
        w, h = self.tam or (round(opciones.width * opciones.scale),
                            round(opciones.height * opciones.scale))
        return iris_web.Resultado(png=png(w, h), nodos=[dict(n) for n in self.nodos],
                                  version="prueba 0")


def ejecutar(argv, capturar=None):
    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        codigo = iris_web.main(argv, capturar=capturar)
    return codigo, out.getvalue(), err.getvalue()


class SinNavegador(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(prefix="iris-web-prueba-")
        self.dir = self._tmp.name
        self.html = os.path.join(self.dir, "pagina.html")
        with open(self.html, "w", encoding="utf-8") as f:
            f.write("<!doctype html><title>Ejemplo</title><h1>Hola</h1>")
        self.salidas = os.path.join(self.dir, "salidas")
        os.mkdir(self.salidas)

    def tearDown(self):
        self._tmp.cleanup()

    def args(self, destino, *extra, objetivo=None):
        return [objetivo or self.html, destino, "--project", "ejemplo",
                "--surface", "inicio", "--width", "40", "--height", "30", *extra]

    # -- direcciones -------------------------------------------------------

    def test_direcciones_admitidas(self):
        for url in ["http://127.0.0.1/", "http://127.0.0.1:8000/a?b=c",
                    "https://localhost/x", "http://LOCALHOST:3000/",
                    "http://[::1]:8080/ruta", "https://[::1]/"]:
            with self.subTest(url=url):
                self.assertEqual(iris_web.direccion_admitida(url), url)
                self.assertTrue(iris_web.url_admitida(url))
        uri = iris_web.direccion_admitida(self.html)
        self.assertTrue(uri.startswith("file://"), uri)
        self.assertTrue(uri.endswith("/pagina.html"), uri)
        self.assertEqual(iris_web.direccion_admitida(uri), uri)
        self.assertTrue(iris_web.url_admitida(uri))
        rel = os.path.relpath(self.html)
        self.assertEqual(iris_web.direccion_admitida(rel), uri)

    def test_direcciones_rechazadas(self):
        for url in ["https://example.com/", "http://127.0.0.1.example.com/",
                    "http://127.0.0.1@example.com/", "http://10.0.0.1/",
                    "http://0.0.0.0:8000/", "http://192.168.1.2/", "http:///x",
                    "http://localhost:99999/", "ftp://127.0.0.1/a",
                    "javascript:alert(1)", "data:text/html,<p>x</p>",
                    "file://otro-equipo/compartido/a.html", "ws://localhost/"]:
            with self.subTest(url=url):
                self.assertFalse(iris_web.url_admitida(url))
                with self.assertRaises(iris_web.ErrorCaptura):
                    iris_web.direccion_admitida(url)
        for ruta in [os.path.join(self.dir, "no-existe.html"), self.dir,
                     "file://" + os.path.join(self.dir, "no-existe.html")]:
            with self.subTest(ruta=ruta):
                with self.assertRaises(iris_web.ErrorCaptura):
                    iris_web.direccion_admitida(ruta)

    def test_rechazo_antes_de_abrir_el_navegador(self):
        falso = Falso()
        destino = os.path.join(self.salidas, "cap")
        codigo, out, err = ejecutar(
            self.args(destino, objetivo="https://example.com/panel?token=secreto"), falso)
        self.assertEqual(codigo, 1)
        self.assertEqual(falso.llamadas, [])
        self.assertIn("example.com/panel", err)
        self.assertNotIn("secreto", err + out)
        self.assertEqual(os.listdir(self.salidas), [])

    def test_sin_parametros(self):
        self.assertEqual(iris_web.sin_parametros("http://u:p@localhost:8000/a/b?t=1#x"),
                         "http://localhost:8000/a/b")
        self.assertEqual(iris_web.sin_parametros("https://[::1]/z?q"), "https://[::1]/z")

    def test_direccion_final(self):
        pedida = "http://127.0.0.1:8000/panel?a=1"
        for final in ["http://127.0.0.1:8000/panel?a=1", "http://127.0.0.1:8000/panel?a=1#x",
                      "HTTP://127.0.0.1:8000/panel?a=1"]:
            with self.subTest(final=final):
                iris_web.comprobar_destino_final(pedida, final)
        iris_web.comprobar_destino_final("http://localhost", "http://localhost/")
        iris_web.comprobar_destino_final("http://localhost:80/a", "http://localhost/a")
        iris_web.comprobar_destino_final("file:///tmp/a%20b.html", "file:///tmp/a b.html")
        casos = [("http://127.0.0.1:8000/panel?t=secreto", "http://127.0.0.1:8000/acceso?v=secreto"),
                 ("http://127.0.0.1:8000/panel?t=secreto", "http://localhost:8000/panel?t=secreto"),
                 ("http://127.0.0.1:8000/panel?t=secreto", "https://example.com/acceso?v=secreto")]
        for pedida, final in casos:
            with self.subTest(final=final):
                with self.assertRaises(iris_web.ErrorCaptura) as ctx:
                    iris_web.comprobar_destino_final(pedida, final)
                msj = str(ctx.exception)
                self.assertIn(iris_web.sin_parametros(pedida), msj)
                self.assertIn(iris_web.sin_parametros(final), msj)
                self.assertNotIn("secreto", msj)

    def test_estado_http(self):
        for estado in [None, 0, 200, 204, 304, 399]:
            iris_web.comprobar_estado_http("http://127.0.0.1/a", estado)
        for estado in [400, 401, 403, 404, 500, 503]:
            with self.subTest(estado=estado), self.assertRaises(iris_web.ErrorCaptura) as ctx:
                iris_web.comprobar_estado_http("http://127.0.0.1/a?t=secreto", estado)
            self.assertIn(str(estado), str(ctx.exception))
            self.assertNotIn("secreto", str(ctx.exception))

    def test_mensaje_de_bloqueo(self):
        m = iris_web.mensaje_bloqueo("post", "http://127.0.0.1:9/enviar?t=secreto#f")
        self.assertIn("POST http://127.0.0.1:9/enviar", m)
        self.assertNotIn("secreto", m)

    def test_guardia_bloquea_metodos(self):
        class Marco:
            parent_frame = None

        class Peticion:
            def __init__(self, metodo, url, navegacion=False):
                self.method, self.url, self.frame = metodo, url, Marco()
                self._nav = navegacion

            def is_navigation_request(self):
                return self._nav

        class Ruta:
            def __init__(self, peticion):
                self.request, self.hecho = peticion, None

            def abort(self, codigo=None):
                self.hecho = "abort"

            def continue_(self):
                self.hecho = "continue"

        opciones = iris_web.Opciones(url="http://127.0.0.1:9/", width=1, height=1,
                                     scale=1, timeout=1)
        casos = [("GET", "http://127.0.0.1:9/a", False, "continue"),
                 ("HEAD", "http://127.0.0.1:9/a", False, "continue"),
                 ("GET", "https://fuentes.example/f.woff2", False, "continue"),
                 ("POST", "http://127.0.0.1:9/enviar?t=secreto", False, "abort"),
                 ("PUT", "http://127.0.0.1:9/x", False, "abort"),
                 ("DELETE", "http://127.0.0.1:9/x", False, "abort"),
                 ("GET", "https://example.com/fuera?t=secreto", True, "abort")]
        for metodo, url, nav, esperado in casos:
            with self.subTest(metodo=metodo, url=url):
                g = iris_web.Guardia(opciones)
                ruta = Ruta(Peticion(metodo, url, nav))
                g.manejar(ruta)
                self.assertEqual(ruta.hecho, esperado)
                if esperado == "continue":
                    g.comprobar()
                else:
                    with self.assertRaises(iris_web.ErrorCaptura) as ctx:
                        g.comprobar()
                    self.assertNotIn("secreto", str(ctx.exception))
                    if metodo != "GET":
                        self.assertIn(f"{metodo} http://127.0.0.1:9/", str(ctx.exception))
        self.assertTrue(iris_web.Guardia.interceptar("HTTP://127.0.0.1/"))
        self.assertFalse(iris_web.Guardia.interceptar("file:///tmp/a.html"))
        self.assertFalse(iris_web.Guardia.interceptar("data:text/plain,x"))

    def test_apertura_fallida_sin_navegar_no_es_redireccion(self):
        """Si page.goto falla antes de navegar, la página sigue en about:blank:
        tras la apertura no se informa como redirección; después, sí."""
        class Pagina:
            url = "about:blank"

        opciones = iris_web.Opciones(url="file:///tmp/pagina.html", width=1, height=1,
                                     scale=1, timeout=1)
        g = iris_web.Guardia(opciones)
        g.page = Pagina()
        g.comprobar(al_abrir=True)  # sin error: el fallo de la apertura explica mejor
        with self.assertRaises(iris_web.ErrorCaptura) as ctx:
            g.comprobar()
        self.assertIn("redirigió", str(ctx.exception))
        g.page.url = "https://example.com/acceso"
        with self.assertRaises(iris_web.ErrorCaptura):
            g.comprobar(al_abrir=True)
        g.bloqueos.append("petición bloqueada")
        g.page.url = "about:blank"
        with self.assertRaises(iris_web.ErrorCaptura) as ctx:
            g.comprobar(al_abrir=True)
        self.assertIn("petición bloqueada", str(ctx.exception))

    # -- estabilidad del árbol (página y reloj falsos) ---------------------

    class ErrorPWFalso(Exception):
        """Hace de playwright.sync_api.Error."""

    class PaginaFalsa:
        """Página cuyo árbol cambia en cada lectura durante `cambios` intentos.

        El reloj es falso: cada llamada avanza el tiempo. La imagen falla como
        Playwright («Timeout Nms exceeded») si recibe un margen menor que lo
        que tarda, que es lo que ocurría al agotar --timeout entre intentos.
        """

        def __init__(self, cambios, tarda_imagen=0.1, fallar_imagen_en=None):
            self.t = 0.0
            self.cambios = cambios          # None: cambia siempre
            self.tarda_imagen = tarda_imagen
            self.fallar_imagen_en = fallar_imagen_en
            self.lecturas = 0
            self.imagenes = 0
            self.margenes = []

        def reloj(self):
            return self.t

        def evaluate(self, fuente, arg=None):
            self.t += 0.01
            if fuente == iris_web._DETENER_ANIMACIONES:
                return None
            self.lecturas += 1
            intento = (self.lecturas - 1) // 2
            if self.cambios is None or intento < self.cambios:
                return [{"id": "body", "text": str(self.lecturas)}]
            return [{"id": "body", "text": "quieto"}]

        def screenshot(self, timeout=None, **_):
            self.imagenes += 1
            self.margenes.append(timeout)
            if self.fallar_imagen_en == self.imagenes:
                raise SinNavegador.ErrorPWFalso("Page.screenshot: Timeout 30000ms exceeded.")
            if timeout is None or timeout < self.tarda_imagen * 1000.0:
                self.t += (timeout or 0) / 1000.0
                raise SinNavegador.ErrorPWFalso(f"Page.screenshot: Timeout {timeout:g}ms exceeded.")
            self.t += self.tarda_imagen
            return b"png"

        def wait_for_timeout(self, ms):
            self.t += ms / 1000.0

    def recoger(self, pagina, limite):
        return iris_web.recoger_estable(pagina, "recolector", limite, limite, None,
                                        error_pw=SinNavegador.ErrorPWFalso,
                                        reloj=pagina.reloj)

    def test_arbol_estable_tras_reintentos(self):
        p = self.PaginaFalsa(cambios=2)
        png, nodos = self.recoger(p, 30.0)
        self.assertEqual(png, b"png")
        self.assertEqual(nodos, [{"id": "body", "text": "quieto"}])
        self.assertEqual(p.imagenes, 3)

    def test_arbol_inestable_da_el_error_previsto(self):
        # Una página que cambia siempre agota --timeout con «no se estabilizó»,
        # nunca con el tiempo agotado genérico de Playwright.
        for limite in [1.0, 1.37, 2.0, 2.55, 5.0, 30.0]:
            for tarda in [0.05, 0.1, 0.4]:
                with self.subTest(limite=limite, tarda=tarda):
                    p = self.PaginaFalsa(cambios=None, tarda_imagen=tarda)
                    with self.assertRaises(iris_web.ErrorCaptura) as ctx:
                        self.recoger(p, limite)
                    self.assertIn("no se estabilizó", str(ctx.exception))
                    self.assertIn(f"{limite:g} s", str(ctx.exception))
                    self.assertGreater(p.imagenes, 0)
                    # Ningún intento empieza sin margen para terminarlo.
                    for m in p.margenes:
                        self.assertGreaterEqual(m, tarda * 1000.0)
                    # Y no se excede el límite más que un intento.
                    self.assertLessEqual(p.t, limite + tarda + 0.1)

    def test_error_de_playwright_tras_inestabilidad(self):
        p = self.PaginaFalsa(cambios=None, fallar_imagen_en=3)
        with self.assertRaises(iris_web.ErrorCaptura) as ctx:
            self.recoger(p, 30.0)
        self.assertIn("no se estabilizó", str(ctx.exception))

    def test_error_de_playwright_sin_inestabilidad_se_propaga(self):
        p = self.PaginaFalsa(cambios=0, fallar_imagen_en=1)
        with self.assertRaises(SinNavegador.ErrorPWFalso):
            self.recoger(p, 30.0)

    def test_inestabilidad_en_main_sale_con_1_y_sin_captura(self):
        destino = os.path.join(self.dir, "cap")

        def inestable(opciones):
            raise iris_web.ErrorCaptura(iris_web.mensaje_inestable(opciones.timeout))

        c, _, err = ejecutar(self.args(destino, "--timeout", "2"), capturar=inestable)
        self.assertEqual(c, 1)
        self.assertIn("no se estabilizó en 2 s", err)
        self.assertFalse(os.path.exists(destino))

    # -- paso a píxeles ----------------------------------------------------

    def test_pixeles_escala_1(self):
        n = iris_web.a_pixeles(NODOS_CSS, 1, 40, 30)
        self.assertEqual([m["box"] for m in n], [[0, 0, 40, 30], [2, 4, 11, 5], [20, 10, 10, 8]])
        self.assertEqual([m.get("font_px") for m in n], [None, 14, 12])
        for m in n:
            self.assertTrue(all(isinstance(v, int) for v in m["box"]))

    def test_pixeles_escala_2(self):
        n = iris_web.a_pixeles(NODOS_CSS, 2, 80, 60)
        self.assertEqual([m["box"] for m in n], [[0, 0, 80, 60], [5, 7, 20, 11], [40, 20, 20, 16]])
        self.assertEqual([m.get("font_px") for m in n], [None, 27, 24])
        self.assertTrue(all(isinstance(m["font_px"], int) for m in n[1:]))

    def test_pixeles_recorta_y_reengancha_padres(self):
        nodos = [
            {"id": "a", "parent": None, "role": "container", "box": [-5, -5, 60, 50], "order": 0},
            {"id": "a/b", "parent": "a", "role": "container", "box": [10, 10, 0.2, 5], "order": 1},
            {"id": "a/b/c", "parent": "a/b", "role": "text", "box": [10, 10, 5, 5], "order": 2,
             "text": "x" * 300},
        ]
        n = iris_web.a_pixeles(nodos, 1, 40, 30)
        self.assertEqual([m["id"] for m in n], ["a", "a/b/c"])
        self.assertEqual(n[0]["box"], [0, 0, 40, 30])
        self.assertEqual(n[1]["parent"], "a")
        self.assertEqual(len(n[1]["text"]), 200)

    def test_pixeles_rechaza_arbol_invalido(self):
        for malo in [[{"id": "a", "role": "boton", "box": [0, 0, 1, 1]}],
                     [{"id": "a", "role": "text", "box": [0, 0, 1]}],
                     [{"id": "a", "role": "text", "box": [0, 0, 1, 1]},
                      {"id": "a", "role": "text", "box": [0, 0, 1, 1]}]]:
            with self.subTest(malo=malo), self.assertRaises(iris_web.ErrorCaptura):
                iris_web.a_pixeles(malo, 1, 40, 30)

    # -- meta.json y captura completa --------------------------------------

    def comprobar_captura(self, destino, scale):
        self.assertEqual(sorted(os.listdir(destino)), sorted(iris_web.ARCHIVOS))
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            meta = json.load(f)
        with open(os.path.join(destino, "tree.json"), encoding="utf-8") as f:
            arbol = json.load(f)
        self.assertEqual(meta["contract"], "iris-capture/1")
        self.assertEqual(meta["project"], "ejemplo")
        self.assertEqual(meta["surface"], "inicio")
        self.assertEqual(meta["scale"], scale)
        self.assertEqual(meta["units"], "screen_px")
        self.assertEqual(meta["screen"], {"width": 40 * scale, "height": 30 * scale})
        self.assertEqual(meta["base"], {"width": 40, "height": 30})
        self.assertEqual(meta["driver"], {"kind": "web", "version": "prueba 0",
                                          "mode": "capture-only"})
        self.assertRegex(meta["captured_at"], r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$")
        self.assertEqual(arbol["contract"], "iris-capture/1")
        self.assertEqual(len(arbol["nodes"]), 3)
        with open(os.path.join(destino, "screen.png"), "rb") as f:
            self.assertEqual(iris_web.medir_png(f.read()), (40 * scale, 30 * scale))
        return meta, arbol

    def test_captura_y_meta_escala_1(self):
        destino = os.path.join(self.salidas, "cap")
        codigo, out, err = ejecutar(self.args(destino), Falso())
        self.assertEqual(codigo, 0, err)
        meta, arbol = self.comprobar_captura(destino, 1)
        self.assertEqual(arbol["nodes"][1]["box"], [2, 4, 11, 5])
        self.assertNotIn("pagina.html", json.dumps(meta))
        self.assertEqual(os.listdir(self.salidas), ["cap"])

    def test_captura_y_meta_escala_2(self):
        destino = os.path.join(self.salidas, "cap")
        codigo, out, err = ejecutar(self.args(destino, "--scale", "2"), Falso())
        self.assertEqual(codigo, 0, err)
        meta, arbol = self.comprobar_captura(destino, 2)
        self.assertEqual(arbol["nodes"][1]["box"], [5, 7, 20, 11])
        self.assertEqual(arbol["nodes"][1]["font_px"], 27)

    def test_surface_es_el_nombre_y_no_la_direccion(self):
        destino = os.path.join(self.salidas, "cap")
        objetivo = "http://127.0.0.1:8765/panel?clave=1"
        codigo, _, err = ejecutar(self.args(destino, objetivo=objetivo), Falso())
        self.assertEqual(codigo, 0, err)
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            texto = f.read()
        self.assertEqual(json.loads(texto)["surface"], "inicio")
        self.assertNotIn("8765", texto)
        self.assertNotIn("panel", texto)

    def test_ruta_de_sesion_no_aparece(self):
        sesion = os.path.join(self.dir, "sesion-secreta-xyz.json")
        with open(sesion, "w", encoding="utf-8") as f:
            f.write('{"cookies": [{"name": "s", "value": "valor-secreto-abc"}], "origins": []}')
        falso = Falso()
        destino = os.path.join(self.salidas, "cap")
        codigo, out, err = ejecutar(self.args(destino, "--storage-state", sesion), falso)
        self.assertEqual(codigo, 0, err)
        self.assertEqual(falso.llamadas[0].storage_state, sesion)
        todo = out + err
        for a in iris_web.ARCHIVOS[1:]:
            with open(os.path.join(destino, a), encoding="utf-8") as f:
                todo += f.read()
        self.assertNotIn("sesion-secreta-xyz", todo)
        self.assertNotIn("valor-secreto-abc", todo)

        # Ni siquiera cuando falla con un mensaje que la nombra.
        error = RuntimeError(f"no se pudo leer {sesion}")
        codigo, out, err = ejecutar(
            self.args(os.path.join(self.salidas, "cap2"), "--storage-state", sesion),
            Falso(error=error))
        self.assertEqual(codigo, 1)
        self.assertNotIn("sesion-secreta-xyz", out + err)

        codigo, out, err = ejecutar(
            self.args(os.path.join(self.salidas, "cap3"), "--storage-state",
                      os.path.join(self.dir, "falta-secreta-xyz.json")), Falso())
        self.assertEqual(codigo, 1)
        self.assertNotIn("falta-secreta-xyz", out + err)

    # -- escritura atómica -------------------------------------------------

    def test_destino_existente_intacto(self):
        destino = os.path.join(self.salidas, "cap")
        os.mkdir(destino)
        with open(os.path.join(destino, "nota.txt"), "w", encoding="utf-8") as f:
            f.write("no tocar")
        falso = Falso()
        codigo, _, err = ejecutar(self.args(destino), falso)
        self.assertEqual(codigo, 1)
        self.assertIn("ya existe", err)
        self.assertEqual(falso.llamadas, [])
        self.assertEqual(os.listdir(destino), ["nota.txt"])
        with open(os.path.join(destino, "nota.txt"), encoding="utf-8") as f:
            self.assertEqual(f.read(), "no tocar")
        self.assertEqual(os.listdir(self.salidas), ["cap"])

        archivo = os.path.join(self.salidas, "archivo")
        with open(archivo, "w", encoding="utf-8") as f:
            f.write("igual")
        with self.assertRaises(iris_web.ErrorCaptura):
            iris_web.escribir_captura(archivo, lambda tmp: None)
        with open(archivo, encoding="utf-8") as f:
            self.assertEqual(f.read(), "igual")

    def test_temporal_junto_al_destino_y_renombrado(self):
        destino = os.path.join(self.salidas, "cap")
        vistas = []

        def producir(tmp):
            vistas.append(tmp)
            self.assertEqual(os.path.dirname(tmp), self.salidas)
            self.assertFalse(os.path.exists(destino))
            for a in iris_web.ARCHIVOS:
                with open(os.path.join(tmp, a), "w", encoding="utf-8") as f:
                    f.write("x")

        self.assertEqual(iris_web.escribir_captura(destino, producir), destino)
        self.assertFalse(os.path.exists(vistas[0]))
        self.assertEqual(os.listdir(self.salidas), ["cap"])

    def test_temporal_limpiada_tras_error(self):
        casos = [
            Falso(error=iris_web.ErrorCaptura("fallo del navegador")),
            Falso(error=RuntimeError("fallo inesperado")),
            Falso(nodos=[]),                  # árbol vacío
            Falso(tam=(10, 10)),              # imagen de tamaño distinto
            Falso(nodos=[{"id": "a", "role": "otro", "box": [0, 0, 5, 5]}]),
        ]
        for i, falso in enumerate(casos):
            with self.subTest(caso=i):
                destino = os.path.join(self.salidas, f"cap{i}")
                codigo, _, err = ejecutar(self.args(destino), falso)
                self.assertEqual(codigo, 1)
                self.assertTrue(err.strip(), "debe explicar el error")
                self.assertEqual(len(falso.llamadas), 1)
                self.assertEqual(os.listdir(self.salidas), [])

        def a_medias(tmp):
            with open(os.path.join(tmp, "screen.png"), "wb") as f:
                f.write(b"parcial")
            raise KeyboardInterrupt

        with self.assertRaises(KeyboardInterrupt):
            iris_web.escribir_captura(os.path.join(self.salidas, "x"), a_medias)
        self.assertEqual(os.listdir(self.salidas), [])

        # Falta un archivo del contrato: tampoco hay captura.
        with self.assertRaises(iris_web.ErrorCaptura):
            iris_web.escribir_captura(os.path.join(self.salidas, "y"), lambda tmp: None)
        self.assertEqual(os.listdir(self.salidas), [])

    def test_arbol_vacio_es_error(self):
        destino = os.path.join(self.salidas, "cap")
        codigo, _, err = ejecutar(self.args(destino), Falso(nodos=[]))
        self.assertEqual(codigo, 1)
        self.assertIn("nodos", err)
        self.assertFalse(os.path.exists(destino))

    # -- Playwright ausente ------------------------------------------------

    def test_falta_playwright(self):
        with mock.patch.dict(sys.modules, {"playwright": None, "playwright.sync_api": None}):
            with self.assertRaises(iris_web.ErrorCaptura) as ctx:
                iris_web.cargar_playwright()
            self.assertIn("IRIS/web/instalar.sh", str(ctx.exception))
            destino = os.path.join(self.salidas, "cap")
            codigo, _, err = ejecutar(self.args(destino))
        self.assertEqual(codigo, 1)
        self.assertIn("IRIS/web/instalar.sh", err)
        self.assertEqual(os.listdir(self.salidas), [])

    # -- CSP de la página ---------------------------------------------------

    def test_contexto_sin_bypass_csp(self):
        """Con un Playwright falso: new_context nunca recibe bypass_csp."""

        class ErrorPW(Exception):
            pass

        class Parada(Exception):
            pass

        recibidas = []

        class Navegador:
            version = "falso 0"

            def new_context(self, **opciones):
                recibidas.append(opciones)
                raise Parada()

            def close(self):
                pass

        class Chromium:
            def launch(self, **opciones):
                return Navegador()

        class PW:
            chromium = Chromium()

        @contextlib.contextmanager
        def sync_playwright():
            yield PW()

        raiz = types.ModuleType("playwright")
        api = types.ModuleType("playwright.sync_api")
        api.Error = ErrorPW
        api.sync_playwright = sync_playwright
        raiz.sync_api = api
        for sesion in (None, os.path.join(self.dir, "sesion-falsa.json")):
            with self.subTest(sesion=sesion):
                recibidas.clear()
                opciones = iris_web.Opciones(url="http://127.0.0.1:9/", width=40, height=30,
                                             scale=1.0, timeout=5.0, storage_state=sesion)
                with mock.patch.dict(sys.modules, {"playwright": raiz,
                                                   "playwright.sync_api": api}):
                    with self.assertRaises(Parada):
                        iris_web.capturar_con_navegador(opciones)
                self.assertEqual(len(recibidas), 1)
                self.assertNotIn("bypass_csp", recibidas[0])
                self.assertEqual(recibidas[0]["reduced_motion"], "reduce")
                self.assertEqual(recibidas[0]["service_workers"], "block")

    def test_estilo_con_hoja_construida(self):
        """preparar_pagina aplica el estilo con CSSStyleSheet en
        document.adoptedStyleSheets, sin add_style_tag."""

        class Pagina:
            def __init__(self, fallo):
                self.fallo = fallo
                self.llamadas = []

            def evaluate(self, guion, *arg):
                self.llamadas.append((guion, arg))
                return self.fallo if guion == iris_web._APLICAR_ESTILO else "loaded"

            def add_style_tag(self, **_):
                raise AssertionError("no se usa add_style_tag")

        pagina = Pagina("")
        iris_web.preparar_pagina(pagina)
        guion, arg = pagina.llamadas[0]
        self.assertIn("CSSStyleSheet", guion)
        self.assertIn("document.adoptedStyleSheets = [...document.adoptedStyleSheets, hoja]",
                      guion)
        self.assertEqual(arg, (iris_web._ESTILO_QUIETO,))
        self.assertEqual(len(pagina.llamadas), 2)  # y después las fuentes

        for fallo in ["el navegador no admite hojas construidas", None]:
            with self.subTest(fallo=fallo):
                pagina = Pagina(fallo)
                with self.assertRaises(iris_web.ErrorCaptura) as ctx:
                    iris_web.preparar_pagina(pagina)
                mensaje = str(ctx.exception)
                self.assertIn("no se pudo aplicar el estilo de captura", mensaje)
                self.assertIn("adoptedStyleSheets", mensaje)
                self.assertIn("la CSP de la página no se desactiva", mensaje)
                self.assertEqual(len(pagina.llamadas), 1)

    # -- códigos de salida -------------------------------------------------

    def test_codigos_de_salida(self):
        destino = os.path.join(self.salidas, "cap")
        base = [self.html, destino, "--project", "ejemplo", "--surface", "inicio"]
        for argv in [[], [self.html], [self.html, destino],
                     [self.html, destino, "--project", "ejemplo"],
                     base + ["--scale", "0"], base + ["--scale", "-1"],
                     base + ["--scale", "nan"], base + ["--width", "0"],
                     base + ["--height", "-3"], base + ["--width", "ancho"],
                     base + ["--timeout", "0"], base + ["--desconocida"],
                     [self.html, destino, "--project", " ", "--surface", "inicio"],
                     [self.html, destino, "--project", "ejemplo", "--surface", ""]]:
            with self.subTest(argv=argv):
                falso = Falso()
                codigo, _, _ = ejecutar(argv, falso)
                self.assertEqual(codigo, 2)
                self.assertEqual(falso.llamadas, [])
        self.assertEqual(os.listdir(self.salidas), [])
        self.assertEqual(ejecutar(["--help"])[0], 0)
        self.assertEqual(ejecutar(self.args(destino), Falso())[0], 0)
        self.assertEqual(ejecutar(self.args(destino), Falso())[0], 1)  # ya existe

    def test_codigos_de_salida_del_programa(self):
        programa = os.path.join(AQUI, "iris_web.py")

        def correr(*argv):
            return subprocess.run([sys.executable, "-B", programa, *argv],
                                  capture_output=True, text=True, timeout=60)

        self.assertEqual(correr().returncode, 2)
        r = correr("https://example.com/", os.path.join(self.salidas, "cap"),
                   "--project", "ejemplo", "--surface", "inicio")
        self.assertEqual(r.returncode, 1, r.stderr)
        self.assertIn("no admitida", r.stderr)
        self.assertEqual(os.listdir(self.salidas), [])


# --------------------------------------------------------------------------
# Con navegador (Playwright + Chromium sin ventana)

OBLIGATORIO = os.environ.get("IRIS_WEB_OBLIGATORIO") == "1"
OPTICS = os.path.normpath(os.path.join(AQUI, "..", "optics"))


def motivo_sin_navegador():
    """None si Playwright y su Chromium arrancan; si no, el motivo."""
    try:
        from playwright.sync_api import sync_playwright
    except ImportError:
        return ("falta Playwright en este Python (la persona debe ejecutar "
                "IRIS/web/instalar.sh)")
    try:
        with sync_playwright() as pw:
            pw.chromium.launch(headless=True).close()
    except Exception as e:  # noqa: BLE001
        linea = (str(e).strip().splitlines() or [type(e).__name__])[0]
        return f"Chromium de Playwright no arranca: {linea}"
    return None


def requerir(motivo):
    """Con IRIS_WEB_OBLIGATORIO=1 la falta es un fallo; sin ella, se omite."""
    if motivo is None:
        return
    if OBLIGATORIO:
        raise AssertionError(f"IRIS_WEB_OBLIGATORIO=1 y {motivo}")
    raise unittest.SkipTest(motivo)


def data_png(ancho, alto):
    import base64
    return "data:image/png;base64," + base64.b64encode(png(ancho, alto)).decode("ascii")


PAGINA_ROLES = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; font: 16px/20px sans-serif; background: #fff; color: #111; }
h1 { margin: 8px; font-size: 24px; line-height: 30px; }
main { display: flex; flex-wrap: wrap; gap: 8px; align-items: flex-start; padding: 8px; }
.caja { background: #eef; padding: 8px; }
a.boton { background: #36c; color: #fff; padding: 4px 8px; }
button { font: 16px/20px sans-serif; }
.icono::before { content: "\\2605"; font-size: 20px; }
.icono2::after { content: ""; display: inline-block; width: 16px; height: 16px; background: #333; }
footer p { margin: 8px; }
</style></head><body>
<header><h1>Título de ejemplo</h1></header>
<main>
<button>Enviar ahora</button>
<a class="boton" href="#x">Enlace con fondo</a>
<a href="#y">Enlace simple</a>
<input type="text" value="valor-escrito-secreto">
<textarea>texto-escrito-secreto</textarea>
<select><option>opcion-secreta</option></select>
<img src="IMAGEN" width="40" height="30" alt="">
<video width="40" height="30"></video>
<svg width="30" height="30"><rect width="30" height="30" fill="#c33"/><text y="20">dentro-svg</text></svg>
<canvas width="30" height="30"></canvas>
<input type="checkbox" checked>
<progress value="3" max="10"></progress>
<i class="icono"></i>
<span class="icono2"></span>
<div class="caja">Dentro de caja</div>
<iframe srcdoc="<p>dentro-iframe</p>" width="100" height="50"></iframe>
</main>
<footer><p>Pie de ejemplo</p></footer>
</body></html>
"""

PAGINA_EXCLUIDOS = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; font: 16px/20px sans-serif; }
p { margin: 0; }
</style></head><body>
<p style="display:none">oculto-display</p>
<p hidden>oculto-hidden</p>
<p style="visibility:hidden">oculto-visibility</p>
<div style="opacity:0"><button>transparente-boton</button></div>
<p style="color:transparent">transparente-texto</p>
<p style="position:absolute; left:10px; top:2000px">fuera-abajo</p>
<p style="position:absolute; left:-500px; top:10px">fuera-izquierda</p>
<div style="position:absolute; left:10px; top:100px; width:100px; height:40px; overflow:hidden">
  <p style="padding-top:200px">recortado-del-todo</p></div>
<button style="position:absolute; left:10px; top:200px; width:120px; height:40px">tapado-boton</button>
<div style="position:absolute; left:0; top:190px; width:200px; height:80px; background:#222; z-index:5"></div>
<div aria-hidden="true" style="pointer-events:none; position:absolute; left:300px; top:10px;
  width:100px; height:40px; background:#ddd">decorativo-texto</div>
<p style="position:absolute; left:300px; top:100px">visible-control</p>
<div style="position:absolute; left:-50px; top:300px; width:200px; height:40px; background:#39c"></div>
</body></html>
"""

PAGINA_TEXTO = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; }
</style></head><body>
<div style="position:absolute; left:100px; top:50px; width:600px; font:20px/40px monospace">Hola</div>
</body></html>
"""

PAGINA_Z = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; }
.c { position: absolute; width: 200px; height: 100px; }
</style></head><body>
<div class="c" style="left:0; top:0; background:#c33; z-index:2"></div>
<div class="c" style="left:100px; top:50px; background:#33c; z-index:1"></div>
<div class="c" style="left:500px; top:0; background:#3c3; z-index:-1"></div>
<div style="position:absolute; left:0; top:300px; width:300px; height:100px; z-index:1">
  <div class="c" style="left:0; top:0; background:#cc3; z-index:100"></div></div>
<div class="c" style="left:100px; top:320px; background:#c3c; z-index:2"></div>
</body></html>
"""

PAGINA_VALOR = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; font: 16px/20px sans-serif; }
</style></head><body>
<form>
<input id="c" value="valor-atributo-oculto">
<input type="password" value="clave-oculta">
<textarea>area-oculta</textarea>
<div contenteditable="true">editable-oculto</div>
</form>
<p id="largo">LARGO</p>
<script>
document.getElementById("c").value = "valor-js-oculto";
document.getElementById("largo").textContent = "palabra ".repeat(60);
</script>
</body></html>
"""

# Campos con role="button" y role="spinbutton": un campo es campo aunque lleve
# otro role. Cada caso va con un valor literal y otro puesto por JavaScript.
PAGINA_CAMPOS_BOTON = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; font: 16px/20px sans-serif; }
main { display: flex; flex-wrap: wrap; gap: 8px; align-items: flex-start; padding: 8px; }
main > * { width: 150px; height: 30px; }
</style></head><body><main>
<input role="button" value="VALOR-INVENTADO-TEXTO">
<input role="button" id="t-js">
<input type="password" role="button" value="VALOR-INVENTADO-CLAVE">
<input type="password" role="button" id="p-js">
<textarea role="button">VALOR-INVENTADO-AREA</textarea>
<textarea role="button" id="a-js"></textarea>
<select role="button"><option>VALOR-INVENTADO-OPCION</option></select>
<select role="button" id="s-js"></select>
<div contenteditable="true" role="button">VALOR-INVENTADO-EDITABLE</div>
<div contenteditable="true" role="button" id="e-js"></div>
<span role="spinbutton" aria-valuenow="7" style="display:inline-block">VALOR-INVENTADO-GIRO</span>
<span role="spinbutton" id="g-js" style="display:inline-block"></span>
<input type="checkbox" role="button" value="VALOR-INVENTADO-CASILLA">
<input type="checkbox" role="button" id="c-js">
<input type="range" role="button" min="0" max="100" value="37">
<input type="range" role="button" id="r-js" min="0" max="100">
<input type="submit" value="Enviar formulario">
<button>Botón normal</button>
</main>
<script>
document.getElementById("t-js").value = "VALOR-JS-TEXTO";
document.getElementById("p-js").value = "VALOR-JS-CLAVE";
document.getElementById("a-js").value = "VALOR-JS-AREA";
const s = document.getElementById("s-js");
s.add(new Option("VALOR-JS-OPCION"));
s.value = "VALOR-JS-OPCION";
document.getElementById("e-js").textContent = "VALOR-JS-EDITABLE";
const g = document.getElementById("g-js");
g.textContent = "VALOR-JS-GIRO";
g.setAttribute("aria-valuetext", "VALOR-JS-GIRO");
document.getElementById("c-js").value = "VALOR-JS-CASILLA";
document.getElementById("r-js").value = "63";
</script>
</body></html>
"""

# Botones y enlaces con fondo que contienen campos: la etiqueta sale solo del
# texto visible de fuera del campo o, si no hay, del aria-label.
PAGINA_BOTON_CON_CAMPO = """<!doctype html><html><head><meta charset="utf-8"><style>
body { margin: 0; font: 16px/20px sans-serif; }
main { display: flex; flex-wrap: wrap; gap: 8px; align-items: flex-start; padding: 8px; }
main > * { min-width: 150px; min-height: 30px; }
a { background: #39c; color: #000; }
</style></head><body><main>
<button>Etiqueta-uno <span contenteditable="true">VALOR-INVENTADO-EDITABLE</span></button>
<button>Etiqueta-dos <span contenteditable="true" id="e-js"></span></button>
<button>Etiqueta-tres <select><option>VALOR-INVENTADO-OPCION</option></select></button>
<button>Etiqueta-cuatro <select id="s-js"></select></button>
<button><textarea>VALOR-INVENTADO-AREA</textarea></button>
<button aria-label="Etiqueta-cinco"><textarea id="a-js"></textarea></button>
<button aria-label="Etiqueta-seis"><span contenteditable="true">VALOR-INVENTADO-SOLO</span></button>
<button>Etiqueta-siete <span><span contenteditable="true">VALOR-INVENTADO-HONDO</span></span></button>
<button aria-label="Ignorada">Etiqueta-ocho <span><b contenteditable="true" id="h-js"></b></span></button>
<button aria-label="Etiqueta-nueve"><span hidden>Escondida</span><span><select><option>VALOR-INVENTADO-HONDA</option></select></span></button>
<button>Botón sin campos</button>
<button>Etiqueta-doce <span role="textbox">VALOR-INVENTADO-ROL-TEXTO</span></button>
<button>Etiqueta-trece <span><span role="combobox">VALOR-INVENTADO-ROL-COMBO</span></span></button>
<button aria-label="Etiqueta-catorce"><span role="listbox"><span>VALOR-INVENTADO-ROL-LISTA</span></span></button>
<button>Etiqueta-quince <span role="searchbox" id="rs-js"></span></button>
<button aria-label="Etiqueta-dieciseis"><span><span role="spinbutton" id="rg-js"></span></span></button>
<button role="combobox">VALOR-INVENTADO-ROL-BOTON</button>
<a href="#x">Etiqueta-diez <span><span contenteditable="true">VALOR-INVENTADO-ENLACE</span></span></a>
<a href="#y" aria-label="Etiqueta-once"><span><textarea id="ea-js"></textarea></span></a>
<a href="#z">Etiqueta-diecisiete <span><span role="spinbutton" aria-valuenow="4">VALOR-INVENTADO-ROL-GIRO</span></span></a>
<a href="#w" aria-label="Etiqueta-dieciocho"><span role="searchbox" id="ra-js"></span></a>
</main>
<script>
document.getElementById("e-js").textContent = "VALOR-JS-EDITABLE";
const s = document.getElementById("s-js");
s.add(new Option("VALOR-JS-OPCION"));
s.value = "VALOR-JS-OPCION";
document.getElementById("a-js").value = "VALOR-JS-AREA";
document.getElementById("h-js").textContent = "VALOR-JS-HONDO";
document.getElementById("ea-js").value = "VALOR-JS-ENLACE";
document.getElementById("rs-js").textContent = "VALOR-JS-ROL-BUSCA";
const rg = document.getElementById("rg-js");
rg.textContent = "VALOR-JS-ROL-GIRO";
rg.setAttribute("aria-valuetext", "VALOR-JS-ROL-GIRO");
document.getElementById("ra-js").textContent = "VALOR-JS-ROL-ENLACE";
</script>
</body></html>
"""


class ConNavegador(unittest.TestCase):
    """Capturas reales con Chromium sin ventana sobre páginas inventadas."""

    @classmethod
    def setUpClass(cls):
        requerir(motivo_sin_navegador())

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(prefix="iris-web-nav-")
        self.dir = self._tmp.name
        self.n = 0

    def tearDown(self):
        self._tmp.cleanup()

    def capturar(self, html, *extra, codigo=0):
        self.n += 1
        ruta = os.path.join(self.dir, f"pagina{self.n}.html")
        with open(ruta, "w", encoding="utf-8") as f:
            f.write(html.replace("IMAGEN", data_png(4, 3)))
        destino = os.path.join(self.dir, f"cap{self.n}")
        argv = [ruta, destino, "--project", "ejemplo", "--surface", f"pagina{self.n}",
                "--width", "800", "--height", "600", "--timeout", "30", *extra]
        c, out, err = ejecutar(argv)
        self.salida = (out or "") + (err or "")
        self.assertEqual(c, codigo, err)
        if codigo != 0:
            self.assertFalse(os.path.exists(destino))
            return destino, None, None, err
        with open(os.path.join(destino, "tree.json"), encoding="utf-8") as f:
            texto = f.read()
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            meta = json.load(f)
        arbol = json.loads(texto)
        self.comprobar_arbol(arbol, meta)
        return destino, arbol, meta, texto

    def comprobar_arbol(self, arbol, meta):
        self.assertEqual(arbol["contract"], "iris-capture/1")
        nodos = arbol["nodes"]
        self.assertTrue(nodos)
        ids = [n["id"] for n in nodos]
        self.assertEqual(len(ids), len(set(ids)), "id repetido")
        self.assertEqual(len({n["order"] for n in nodos}), len(nodos), "order repetido")
        w, h = meta["screen"]["width"], meta["screen"]["height"]
        for n in nodos:
            self.assertIn(n["role"], iris_web.ROLES)
            self.assertTrue(n["parent"] is None or n["parent"] in ids, n)
            x, y, bw, bh = n["box"]
            self.assertTrue(all(isinstance(v, int) for v in n["box"]), n)
            self.assertTrue(bw > 0 and bh > 0 and x >= 0 and y >= 0
                            and x + bw <= w and y + bh <= h, n)
            if "text" in n:
                self.assertLessEqual(len(n["text"]), 200)

    @staticmethod
    def buscar(nodos, **campos):
        return [n for n in nodos if all(n.get(k) == v for k, v in campos.items())]

    def uno(self, nodos, **campos):
        r = self.buscar(nodos, **campos)
        self.assertEqual(len(r), 1, f"{campos}: {r}")
        return r[0]

    # -- roles -------------------------------------------------------------

    def test_roles(self):
        _, arbol, meta, texto = self.capturar(PAGINA_ROLES)
        nodos = arbol["nodes"]
        self.assertEqual(meta["driver"]["kind"], "web")
        self.assertEqual(meta["driver"]["mode"], "capture-only")

        boton = self.uno(nodos, role="button", native="button")
        self.assertEqual(boton["text"], "Enviar ahora")
        self.assertEqual(boton["id"], "body/main[0]/button[0]")
        self.assertEqual(boton["parent"], "body/main[0]")
        self.assertEqual(boton["font_px"], 16)
        self.assertEqual(self.uno(nodos, role="button", native="a")["text"], "Enlace con fondo")
        self.uno(nodos, role="text", native="a", text="Enlace simple")
        for nat in ["input:text", "textarea", "select"]:
            self.uno(nodos, role="textbox", native=nat)
        for nat in ["img", "video"]:
            self.uno(nodos, role="image", native=nat)
        for nat in ["svg", "canvas", "input:checkbox", "iframe", "i", "span"]:
            self.uno(nodos, role="graphic", native=nat)
        self.uno(nodos, role="progress", native="progress")
        main = self.uno(nodos, role="region", native="main")
        cab = self.uno(nodos, role="region", native="header")
        self.uno(nodos, role="region", native="footer")
        h1 = self.uno(nodos, role="text", native="h1", text="Título de ejemplo")
        self.assertEqual(h1["parent"], cab["id"])
        self.assertEqual(h1["font_px"], 24)
        caja = self.uno(nodos, role="container", native="div")
        self.assertEqual(caja["parent"], main["id"])
        dentro = self.uno(nodos, role="text", text="Dentro de caja")
        self.assertEqual(dentro["parent"], caja["id"])
        self.uno(nodos, role="text", native="p", text="Pie de ejemplo")

        # No entra en botones, campos, svg ni iframes.
        hojas = {n["id"] for n in nodos if n["role"] in ("button", "textbox", "graphic", "image")}
        for n in nodos:
            self.assertNotIn(n["parent"], hojas, n)
        for prohibido in ["dentro-svg", "dentro-iframe", "valor-escrito-secreto",
                          "texto-escrito-secreto", "opcion-secreta"]:
            self.assertNotIn(prohibido, texto)

    def test_icono_before(self):
        _, arbol, _, _ = self.capturar(PAGINA_ROLES)
        icono = self.uno(arbol["nodes"], role="graphic", native="i")
        self.assertNotIn("text", icono)
        x, y, w, h = icono["box"]
        self.assertGreater(w, 5)
        self.assertGreater(h, 5)
        self.assertEqual(self.uno(arbol["nodes"], role="graphic", native="span")["box"][2], 16)

    # -- exclusiones -------------------------------------------------------

    def test_excluidos(self):
        _, arbol, _, texto = self.capturar(PAGINA_EXCLUIDOS)
        for oculto in ["oculto-display", "oculto-hidden", "oculto-visibility",
                       "transparente-boton", "transparente-texto", "fuera-abajo",
                       "fuera-izquierda", "recortado-del-todo", "tapado-boton",
                       "decorativo-texto"]:
            self.assertNotIn(oculto, texto)
        nodos = arbol["nodes"]
        self.uno(nodos, role="text", text="visible-control")
        self.assertEqual(self.buscar(nodos, role="button"), [])
        # La caja que asoma por la izquierda se recorta a la parte visible.
        self.uno(nodos, role="container", box=[0, 300, 150, 40])
        # La capa que tapa el botón sí se emite.
        self.uno(nodos, role="container", box=[0, 190, 200, 80])

    # -- caja del texto ----------------------------------------------------

    def test_caja_del_texto(self):
        _, arbol, _, _ = self.capturar(PAGINA_TEXTO)
        t = self.uno(arbol["nodes"], role="text", text="Hola")
        x, y, w, h = t["box"]
        self.assertEqual(x, 100)
        self.assertTrue(50 <= y <= 64, t)          # dentro de la línea de 40 px
        self.assertTrue(y + h <= 90, t)
        self.assertTrue(20 <= w <= 100, t)         # el texto, no el bloque de 600 px
        self.assertTrue(10 <= h < 40, t)
        self.assertEqual(t["font_px"], 20)
        self.assertEqual(t["native"], "div")

    def test_escala_2(self):
        destino, arbol, meta, _ = self.capturar(PAGINA_TEXTO, "--scale", "2")
        self.assertEqual(meta["scale"], 2)
        self.assertEqual(meta["screen"], {"width": 1600, "height": 1200})
        self.assertEqual(meta["base"], {"width": 800, "height": 600})
        with open(os.path.join(destino, "screen.png"), "rb") as f:
            self.assertEqual(iris_web.medir_png(f.read()), (1600, 1200))
        t = self.uno(arbol["nodes"], role="text", text="Hola")
        self.assertEqual(t["box"][0], 200)
        self.assertTrue(100 <= t["box"][1] <= 128, t)
        self.assertEqual(t["font_px"], 40)

    # -- orden de pintado --------------------------------------------------

    def test_z_index(self):
        _, arbol, _, _ = self.capturar(PAGINA_Z)
        nodos = arbol["nodes"]
        orden = {tuple(n["box"]): n["order"] for n in nodos}
        a, b = orden[(0, 0, 200, 100)], orden[(100, 50, 200, 100)]
        neg = orden[(500, 0, 200, 100)]
        dentro, fuera = orden[(0, 300, 200, 100)], orden[(100, 320, 200, 100)]
        self.assertLess(b, a, "z-index 2 se pinta encima de z-index 1 aunque vaya antes")
        self.assertLess(neg, b, "z-index negativo va debajo")
        self.assertLess(dentro, fuera,
                        "z-index 100 dentro de un contexto con z-index 1 queda bajo z-index 2")

    # -- valor ausente y límite de texto -----------------------------------

    def test_valor_ausente(self):
        destino, arbol, _, texto = self.capturar(PAGINA_VALOR)
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            texto += f.read()
        for oculto in ["valor-atributo-oculto", "valor-js-oculto", "clave-oculta",
                       "area-oculta", "editable-oculto"]:
            self.assertNotIn(oculto, texto)
        campos = self.buscar(arbol["nodes"], role="textbox")
        self.assertEqual(sorted(n["native"] for n in campos),
                         ["div", "input:password", "input:text", "textarea"])
        for n in campos:
            self.assertNotIn("text", n)
        largo = self.uno(arbol["nodes"], role="text", native="p")
        self.assertEqual(len(largo["text"]), 200)
        self.assertTrue(largo["text"].startswith("palabra palabra"))

    def test_campos_antes_que_role_button(self):
        destino, arbol, _, texto = self.capturar(PAGINA_CAMPOS_BOTON)
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            texto += f.read()
        texto += self.salida
        for oculto in ["VALOR-INVENTADO", "VALOR-JS"]:
            self.assertNotIn(oculto, texto)
        nodos = arbol["nodes"]
        # Ningún campo sale como botón: los únicos botones son los nativos.
        botones = self.buscar(nodos, role="button")
        self.assertEqual(sorted(n["native"] for n in botones), ["button", "input:submit"])
        self.assertEqual(self.uno(nodos, role="button", native="input:submit")["text"],
                         "Enviar formulario")
        self.assertEqual(self.uno(nodos, role="button", native="button")["text"],
                         "Botón normal")
        # Campos, spinbutton incluido, como textbox y sin texto.
        campos = self.buscar(nodos, role="textbox")
        self.assertEqual(sorted(n["native"] for n in campos),
                         ["div", "div", "input:password", "input:password",
                          "input:text", "input:text", "select", "select",
                          "span", "span", "textarea", "textarea"])
        for n in campos:
            self.assertNotIn("text", n)
        # Casillas y rangos conservan su rol y no copian texto.
        for role, nat in [("graphic", "input:checkbox"), ("progress", "input:range")]:
            r = self.buscar(nodos, role=role, native=nat)
            self.assertEqual(len(r), 2, r)
            for n in r:
                self.assertNotIn("text", n)
        # Ningún nodo de texto sale de dentro de un campo.
        self.assertEqual(self.buscar(nodos, role="text"), [])
        for n in nodos:
            self.assertNotIn(n.get("text", ""), ["37", "63"])

    def test_boton_que_contiene_un_campo(self):
        destino, arbol, _, texto = self.capturar(PAGINA_BOTON_CON_CAMPO)
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            texto += f.read()
        texto += self.salida
        for oculto in ["VALOR-INVENTADO", "VALOR-JS", "Escondida", "Ignorada"]:
            self.assertNotIn(oculto, texto)
        nodos = arbol["nodes"]
        b = "body/main[0]/button[{}]".format
        a = "body/main[0]/a[{}]".format
        esperado = {
            b(0): "Etiqueta-uno",       # contenteditable con valor literal
            b(1): "Etiqueta-dos",       # contenteditable con valor por JavaScript
            b(2): "Etiqueta-tres",      # select con opción literal
            b(3): "Etiqueta-cuatro",    # select con opción por JavaScript
            b(4): None,                 # textarea sin texto exterior ni aria-label
            b(5): "Etiqueta-cinco",     # textarea por JavaScript, con aria-label
            b(6): "Etiqueta-seis",      # solo el campo: se usa el aria-label
            b(7): "Etiqueta-siete",     # campo a dos niveles
            b(8): "Etiqueta-ocho",      # el texto exterior manda sobre el aria-label
            b(9): "Etiqueta-nueve",     # texto oculto no cuenta; select a dos niveles
            b(10): "Botón sin campos",  # sin campos: el mismo texto que antes
            # Campos definidos por su rol ARIA (textbox, combobox, listbox,
            # searchbox, spinbutton), con valor literal y por JavaScript.
            b(11): "Etiqueta-doce",     # role=textbox
            b(12): "Etiqueta-trece",    # role=combobox a dos niveles
            b(13): "Etiqueta-catorce",  # role=listbox sin texto exterior: aria-label
            b(14): "Etiqueta-quince",   # role=searchbox por JavaScript
            b(15): "Etiqueta-dieciseis",  # role=spinbutton a dos niveles: aria-label
            b(16): None,                # el propio botón con role=combobox: sin texto
            a(0): "Etiqueta-diez",      # enlace con fondo, campo a dos niveles
            a(1): "Etiqueta-once",      # enlace con fondo, sin texto: aria-label
            a(2): "Etiqueta-diecisiete",  # enlace con fondo, role=spinbutton a dos niveles
            a(3): "Etiqueta-dieciocho",   # enlace con fondo, role=searchbox: aria-label
        }
        botones = {n["id"]: n for n in self.buscar(nodos, role="button")}
        self.assertEqual(sorted(botones), sorted(esperado))
        for ident, etiqueta in esperado.items():
            if etiqueta is None:
                self.assertNotIn("text", botones[ident], ident)
            else:
                self.assertEqual(botones[ident].get("text"), etiqueta, ident)
        # No se entra en el botón: ningún campo ni texto de dentro sale aparte.
        self.assertEqual(self.buscar(nodos, role="textbox"), [])
        self.assertEqual(self.buscar(nodos, role="text"), [])

    # -- estabilidad y errores ---------------------------------------------

    def test_dos_capturas_mismo_arbol(self):
        _, a, _, _ = self.capturar(PAGINA_ROLES)
        _, b, _, _ = self.capturar(PAGINA_ROLES)
        self.assertEqual(a["nodes"], b["nodes"])

    def test_arbol_inestable_agota_el_tiempo(self):
        # El texto cambia cada pocos milisegundos: el árbol de antes y el de
        # después de la imagen nunca coinciden y se agota --timeout. El
        # --timeout cuenta también el arranque de Chromium, que en frío puede
        # tardar varios segundos: se deja margen para que la página llegue a
        # abrirse y la inestabilidad se observe.
        html = ("<!doctype html><html><head><meta charset=\"utf-8\"></head><body>"
                "<p id=\"c\">0</p><script>let i = 0; setInterval(() => {"
                "document.getElementById('c').textContent = 'cuenta ' + (++i);"
                "}, 2);</script></body></html>")
        import time
        inicio = time.monotonic()
        _, _, _, err = self.capturar(html, "--timeout", "15", codigo=1)
        self.assertIn("no se estabilizó en 15 s", err)
        self.assertNotIn("Timeout", err)
        self.assertLess(time.monotonic() - inicio, 15 + 10)
        self.assertEqual(sorted(os.listdir(self.dir)), ["pagina1.html"])

    def test_arbol_vacio_es_error(self):
        _, _, _, err = self.capturar("<!doctype html><html><body></body></html>", codigo=1)
        self.assertIn("nodos", err)
        self.assertEqual(sorted(os.listdir(self.dir)), ["pagina1.html"])

    # -- iris-optics -------------------------------------------------------

    def test_captura_de_ejemplo_en_iris_optics(self):
        import shutil
        go = shutil.which("go")
        requerir(None if go else "falta go para compilar iris-optics")
        destino, _, _, _ = self.capturar(PAGINA_ROLES)
        binario = os.path.join(self.dir, "iris-optics")
        r = subprocess.run([go, "build", "-o", binario, "./cmd/iris-optics"], cwd=OPTICS,
                           capture_output=True, text=True, timeout=600)
        self.assertEqual(r.returncode, 0, r.stderr)
        for orden in ["ink", "grid", "phi"]:
            with self.subTest(orden=orden):
                r = subprocess.run([binario, orden, destino], capture_output=True,
                                   text=True, timeout=120)
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertIsInstance(json.loads(r.stdout), dict)


# --------------------------------------------------------------------------
# Con navegador y un servidor local (http.server de la biblioteca estándar)

COOKIE_NOMBRE = "sesion"
COOKIE_VALOR = "valor-secreto-abc"


def pagina(titulo, cuerpo=""):
    return ("<!doctype html><html><head><meta charset=\"utf-8\"><style>"
            "body { margin: 0; font: 16px/20px sans-serif; } h1 { margin: 8px; }"
            f"</style></head><body><h1>{titulo}</h1>{cuerpo}</body></html>")


PAGINA_PANEL = pagina("Panel de ejemplo", "<p>Contenido con sesión</p>")
PAGINA_ACCESO = pagina("Acceso de ejemplo", "<form><input name=\"usuario\"></form>")
PAGINA_NO_ENCONTRADA = pagina("No encontrada")
PAGINA_POST = pagina("Envío automático", """<script>
fetch("/enviar?dato=param-secreto", {method: "POST", body: "cuerpo-secreto"}).catch(() => {});
</script>""")

# CSP estricta: ni estilos ni guiones de la página, y Trusted Types obligatorio.
CSP_ESTRICTA = "default-src 'none'; require-trusted-types-for 'script'"
PAGINA_CSP_ESTRICTA = pagina("Política estricta",
                             '<p>Texto de ejemplo</p><input id="campo" placeholder="Escribe aquí">')
# CSP que prohíbe imágenes: la imagen no debe pedirse ni verse.
CSP_SIN_IMAGENES = "img-src 'none'"
PAGINA_CSP_IMAGENES = pagina(
    "Sin imágenes",
    '<img id="prohibida" src="/imagen-prohibida.png" width="40" height="30" alt="">'
    '<input id="campo" placeholder="Escribe aquí">')
# Página con su propia hoja construida, que debe seguir aplicada.
PAGINA_HOJAS_PROPIAS = pagina("Hojas propias", """<p id="marca">Texto marcado</p>
<input id="campo" placeholder="Escribe aquí"><script>
const propia = new CSSStyleSheet();
propia.replaceSync("#marca { color: rgb(1, 2, 3); }");
document.adoptedStyleSheets = [propia];
</script>""")

# Lo que se mide en la página justo después de preparar_pagina.
MEDIR_PAGINA = """() => {
  const campo = document.querySelector('#campo');
  const marca = document.querySelector('#marca');
  const img = document.querySelector('#prohibida');
  const est = campo ? getComputedStyle(campo) : null;
  return {
    transicion: est ? est.transitionProperty : null,
    duracion: est ? est.transitionDuration : null,
    cursor: est ? est.caretColor : null,
    color_marca: marca ? getComputedStyle(marca).color : null,
    ancho_imagen: img ? img.naturalWidth : null,
    margen_cuerpo: getComputedStyle(document.body).marginTop,
    hojas: Array.from(document.adoptedStyleSheets,
                      h => Array.from(h.cssRules, r => r.cssText).join(' ')),
  };
}"""


class _Manejador(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):  # sin ruido en stderr
        pass

    def _responder(self, codigo, cuerpo="", cabeceras=()):
        datos = cuerpo.encode("utf-8")
        self.send_response(codigo)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(datos)))
        for k, v in cabeceras:
            self.send_header(k, v)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(datos)

    def _anotar(self):
        self.server.vistas.append((self.command, self.path, self.headers.get("Cookie") or ""))

    def do_GET(self):
        self._anotar()
        ruta = urlsplit(self.path).path
        cookie = self.headers.get("Cookie") or ""
        if ruta == "/panel":
            if f"{COOKIE_NOMBRE}={COOKIE_VALOR}" in cookie:
                self._responder(200, PAGINA_PANEL)
            else:
                self._responder(302, cabeceras=[
                    ("Location", "/acceso?vuelta=panel&token=param-secreto")])
        elif ruta == "/acceso":
            self._responder(200, PAGINA_ACCESO)
        elif ruta == "/envio-automatico":
            self._responder(200, PAGINA_POST)
        elif ruta == "/csp-estricta":
            self._responder(200, PAGINA_CSP_ESTRICTA,
                            [("Content-Security-Policy", CSP_ESTRICTA)])
        elif ruta == "/csp-imagenes":
            self._responder(200, PAGINA_CSP_IMAGENES,
                            [("Content-Security-Policy", CSP_SIN_IMAGENES)])
        elif ruta == "/imagen-prohibida.png":
            datos = png(40, 30)
            self.send_response(200)
            self.send_header("Content-Type", "image/png")
            self.send_header("Content-Length", str(len(datos)))
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(datos)
        elif ruta == "/hojas-propias":
            self._responder(200, PAGINA_HOJAS_PROPIAS)
        else:
            self._responder(404, PAGINA_NO_ENCONTRADA)

    do_HEAD = do_GET

    def _escritura(self):
        self._anotar()
        largo = int(self.headers.get("Content-Length") or 0)
        if largo:
            self.rfile.read(largo)
        self._responder(200, "aceptado")

    do_POST = do_PUT = do_DELETE = do_PATCH = _escritura


class ConServidor(unittest.TestCase):
    """Redirección al acceso, HTTP 404, POST automático bloqueado, sesión y
    CSP de la página (estricta, sin imágenes y con hojas construidas propias)."""

    @classmethod
    def setUpClass(cls):
        requerir(motivo_sin_navegador())
        cls.servidor = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Manejador)
        cls.servidor.daemon_threads = True
        cls.servidor.vistas = []
        cls.hilo = threading.Thread(target=cls.servidor.serve_forever, daemon=True)
        cls.hilo.start()
        cls.base = f"http://127.0.0.1:{cls.servidor.server_address[1]}"

    @classmethod
    def tearDownClass(cls):
        cls.servidor.shutdown()
        cls.servidor.server_close()
        cls.hilo.join(timeout=10)

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(prefix="iris-web-srv-")
        self.dir = self._tmp.name
        self.servidor.vistas.clear()
        self.n = 0

    def tearDown(self):
        self._tmp.cleanup()

    def capturar(self, ruta, *extra):
        self.n += 1
        destino = os.path.join(self.dir, f"cap{self.n}")
        argv = [self.base + ruta, destino, "--project", "ejemplo", "--surface", "panel",
                "--width", "800", "--height", "600", "--timeout", "30", *extra]
        codigo, out, err = ejecutar(argv)
        return destino, codigo, out, err

    def sin_captura(self, destino):
        self.assertFalse(os.path.exists(destino))
        restos = [n for n in os.listdir(self.dir) if n.startswith(".")]
        self.assertEqual(restos, [], "quedó una carpeta temporal")

    def test_redireccion_al_acceso(self):
        destino, codigo, out, err = self.capturar("/panel?t=param-secreto")
        self.assertEqual(codigo, 1, out + err)
        self.sin_captura(destino)
        self.assertIn(f"{self.base}/panel", err)
        self.assertIn(f"{self.base}/acceso", err)
        self.assertNotIn("param-secreto", out + err)
        rutas = [urlsplit(p).path for _, p, _ in self.servidor.vistas]
        self.assertIn("/acceso", rutas, "la redirección debió seguirse hasta el acceso")

    def test_http_404(self):
        destino, codigo, out, err = self.capturar("/no-existe?q=param-secreto")
        self.assertEqual(codigo, 1, out + err)
        self.sin_captura(destino)
        self.assertIn("404", err)
        self.assertIn(f"{self.base}/no-existe", err)
        self.assertNotIn("param-secreto", out + err)

    def test_post_automatico_bloqueado(self):
        destino, codigo, out, err = self.capturar("/envio-automatico")
        self.assertEqual(codigo, 1, out + err)
        self.sin_captura(destino)
        self.assertIn(f"POST {self.base}/enviar", err)
        self.assertNotIn("param-secreto", out + err)
        self.assertNotIn("cuerpo-secreto", out + err)
        metodos = [m for m, _, _ in self.servidor.vistas]
        self.assertIn("GET", metodos)
        self.assertNotIn("POST", metodos, "el POST llegó al servidor")

    def test_sesion_funciona_sin_aparecer(self):
        sesion = os.path.join(self.dir, "sesion-secreta-xyz.json")
        estado = {"cookies": [{"name": COOKIE_NOMBRE, "value": COOKIE_VALOR,
                               "domain": "127.0.0.1", "path": "/", "expires": -1,
                               "httpOnly": True, "secure": False, "sameSite": "Lax"}],
                  "origins": []}
        with open(sesion, "w", encoding="utf-8") as f:
            json.dump(estado, f)
        destino, codigo, out, err = self.capturar("/panel", "--storage-state", sesion)
        self.assertEqual(codigo, 0, out + err)

        # La sesión funciona: el servidor recibió la cookie y se capturó el panel.
        self.assertTrue(any(urlsplit(p).path == "/panel" and COOKIE_VALOR in c
                            for _, p, c in self.servidor.vistas))
        with open(os.path.join(destino, "tree.json"), encoding="utf-8") as f:
            arbol_texto = f.read()
        with open(os.path.join(destino, "meta.json"), encoding="utf-8") as f:
            meta_texto = f.read()
        textos = [n.get("text") for n in json.loads(arbol_texto)["nodes"]]
        self.assertIn("Panel de ejemplo", textos)
        self.assertNotIn("Acceso de ejemplo", textos)
        self.assertEqual(json.loads(meta_texto)["surface"], "panel")

        # Ni la ruta ni el contenido aparecen en la salida, los mensajes ni meta.json.
        todo = out + err + meta_texto + arbol_texto
        for secreto in ["sesion-secreta-xyz", COOKIE_VALOR, "storage", "cookies"]:
            self.assertNotIn(secreto, todo)

        # Si falla con sesión, el mensaje tampoco la nombra.
        destino, codigo, out, err = self.capturar("/no-existe", "--storage-state", sesion)
        self.assertEqual(codigo, 1)
        self.assertIn("404", err)
        self.assertNotIn("sesion-secreta-xyz", out + err)
        self.assertNotIn(COOKIE_VALOR, out + err)

    # -- CSP de la página ---------------------------------------------------

    def capturar_midiendo(self, ruta):
        """Captura con la preparación real y mide la página justo después."""
        medidas = []
        original = iris_web.preparar_pagina

        def preparar(page):
            original(page)
            medidas.append(page.evaluate(MEDIR_PAGINA))

        with mock.patch.object(iris_web, "preparar_pagina", preparar):
            destino, codigo, out, err = self.capturar(ruta)
        self.assertEqual(codigo, 0, out + err)
        self.assertEqual(len(medidas), 1)
        return destino, medidas[0]

    def comprobar_estilo_quieto(self, m):
        self.assertEqual(m["transicion"], "none", m)
        self.assertEqual(m["duracion"], "0s", m)
        self.assertIn(m["cursor"], ("transparent", "rgba(0, 0, 0, 0)"), m)

    def test_csp_estricta(self):
        destino, m = self.capturar_midiendo("/csp-estricta")
        self.comprobar_estilo_quieto(m)
        with open(os.path.join(destino, "tree.json"), encoding="utf-8") as f:
            textos = [n.get("text") for n in json.load(f)["nodes"]]
        self.assertIn("Política estricta", textos)
        # La CSP sigue activa: la etiqueta <style> de la página (body con
        # margin 0) queda bloqueada y el cuerpo conserva el margen por defecto.
        self.assertEqual(m["margen_cuerpo"], "8px", m)

    def test_csp_que_prohibe_imagenes(self):
        _, m = self.capturar_midiendo("/csp-imagenes")
        self.comprobar_estilo_quieto(m)
        rutas = [urlsplit(p).path for _, p, _ in self.servidor.vistas]
        self.assertIn("/csp-imagenes", rutas)
        self.assertNotIn("/imagen-prohibida.png", rutas,
                         "la imagen prohibida por la CSP llegó a pedirse")
        self.assertEqual(m["ancho_imagen"], 0, "la imagen prohibida por la CSP se cargó")

    def test_hojas_propias_se_conservan(self):
        _, m = self.capturar_midiendo("/hojas-propias")
        self.comprobar_estilo_quieto(m)
        self.assertEqual(m["color_marca"], "rgb(1, 2, 3)", m)
        self.assertEqual(len(m["hojas"]), 2, m)
        self.assertIn("#marca", m["hojas"][0])
        self.assertIn("caret-color", m["hojas"][1])


if __name__ == "__main__":
    unittest.main()
