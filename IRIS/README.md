# IRIS CORE: el ojo de Black Factory

IRIS deja de juzgar la interfaz «a ciegas»: cada pantalla se captura con el
contrato `iris-capture/1` y se mide antes de que un modelo opine. El principio
rector es el del autor, «no soy corredor, soy un artista»: se mira el conjunto,
pero se trabaja pieza a pieza.

| Paso | Estado |
|---|---|
| I0. Quién ve y quién genera imágenes | hecho (fuera del repo) |
| I1. Contrato `iris-capture/1` y driver de Godot | hecho, en `iris-lab` (fuera del repo) |
| **I2. `iris-optics` v0** | **este módulo** |
| I3. Driver de Godot integrado en el proyecto | pendiente |
| I4. Enganche en `4_Revisores` | hecho |
| I5. `visual_dna.json` en el repo de cada proyecto, con el mapa en 0_Brain | pendiente |
| I6. Juicio dual y fusión de UI y UX | pendiente |
| I7. Taller de Piezas | pendiente |
| IW1. Driver web (`IRIS/web/iris_web.py`, Playwright + Chromium) | hecho |
| IW2. Otros navegadores (p. ej. ego-lite) con el mismo recolector | pendiente |

Si la tarea incluye capturas en `iris/`, [`4_Revisores`](../4_Revisores/README.md#medición-óptica-iris)
guarda las mediciones en `packet.json` y las resume en `packet.md`.
Al comprobar la revisión, `6_Filtro_de_Riesgo` recalcula las mediciones y
rechaza el paquete si difieren de las guardadas.

## `iris-optics` (I2)

Motor óptico determinista en Go, solo con la biblioteca estándar. Es un módulo
propio (`IRIS/optics`). **Solo mide**: devuelve números en JSON, sin red, sin
modelos y sin veredictos. Los umbrales los fijará el perfil de dominio
(`DOMAIN_PROFILE`), y φ es una métrica entre varias, no una regla única.

```bash
cd IRIS/optics && go build -o ../iris-optics ./cmd/iris-optics
IRIS/iris-optics ink  <captura>                    # tinta, fondo, color, APCA y peso óptico por nodo
IRIS/iris-optics grid <captura> [--base 4|8] [--tol 2]   # retícula y casi-alineaciones
IRIS/iris-optics phi  <captura>                    # proporciones frente a φ
IRIS/iris-optics ssim <a.png> <b.png>              # similitud estructural
IRIS/iris-optics diff <a.png> <b.png> [--thr n]    # píxeles distintos y su caja
IRIS/iris-optics dna build <captura>... > visual_dna.json
IRIS/iris-optics dna compare visual_dna.json <captura>
```

Códigos de salida: `0` medido, `1` error, `2` uso incorrecto. **Una captura
inválida es un error**, sea por falta de un archivo, un contrato distinto, un
rol fuera del vocabulario, un id repetido, una caja vacía o fuera de la
pantalla, o un tamaño que no cuadra con `meta.json`. IRIS no mide a ciegas: la
producción se pausa.

### Qué mide

- **`ink`** (especificación del banco de I2, verificada contra la verdad):
  - para cada nodo `text`, `button`, `image` o `graphic`, el fondo es el color
    más frecuente del perímetro, y tinta es todo píxel que se aparta más de 32
    por canal;
  - devuelve la caja mínima de la tinta, su color más frecuente y el contraste
    APCA-W3 0.0.98G (`lc`);
  - también `ink_ratio`, la tinta entre el área de la caja: es el peso óptico,
    que sirve para comparar iconos vecinos del mismo tamaño nominal.
- **`grid`:**
  - comprueba los bordes de cada caja frente a la retícula base, en px lógicos,
    que son los de `screen.png` divididos por `meta.scale`. Un borde a menos de
    medio píxel de pantalla de un múltiplo cuenta como alineado;
  - las **casi-alineaciones** son hermanos cuyos bordes o centros difieren más
    de 0 y hasta `--tol` px lógicos.
- **`phi`:**
  - `aspect`: lado mayor entre lado menor de contenedores, regiones, imágenes,
    botones y gráficos;
  - `split-x` y `split-y`: cómo divide el espacio un padre con exactamente dos
    hijos;
  - `type-scale`: la razón entre tamaños de letra consecutivos (`font_px`);
  - `mass-void`: los píxeles de fondo entre los de tinta, en toda la pantalla;
  - cada razón lleva `err = |valor − φ| / φ`, y `mean_err` las resume por tipo.
- **`dna`:** la huella de las pantallas maestras (`iris-visual-dna/1`):
  - paleta en celdas OKLab (L en 10 tramos; a y b en 8);
  - escala de espaciado, con las separaciones entre hermanos y los márgenes
    respecto al padre;
  - tamaños de letra.
  
  `compare` da:
  - la distancia de paleta (variación total, de 0 a 1);
  - los colores que ocupan al menos un 1 % y la huella no tiene;
  - las separaciones y los tamaños de letra nuevos.
  
  Las celdas por debajo del 0,1 % no entran en la huella, así que una maestra
  comparada consigo misma da una distancia cercana a 0, no exactamente 0.
- **`ssim` y `diff`** siguen la especificación del banco: `ssim` es igual que
  scikit-image con `gaussian_weights=True`, y `diff` cuenta los píxeles cuya
  mayor diferencia por canal supera `--thr`.

### Fuera de v0

Los radios de borde (necesitan detección de contornos), el `DOMAIN_PROFILE` con
sus umbrales e `impeccable detect` para web.

## Driver web (IW1)

`IRIS/web/iris_web.py` captura una página web local con el contrato
`iris-capture/1` (`screen.png`, `tree.json`, `meta.json`), así `iris-optics` y
los revisores miden un proyecto web igual que uno de Godot. Se divide en dos
piezas:

- `IRIS/web/recolector.js` lee la página y devuelve los nodos del contrato;
- `iris_web.py` abre la página con Playwright y Chromium sin ventana y con
  perfil vacío. Otro navegador se podrá añadir sin tocar el recolector.

**Solo captura**: no hace clics, no escribe en campos y no envía formularios.
Si algo falla no hay captura: se escribe en una carpeta temporal junto al
destino y se renombra al final.

### Instalación

La persona (nunca un agente) ejecuta una vez:

```bash
bash IRIS/web/instalar.sh
```

Crea `$HOME/.blackfactory/iris/venv`, instala Playwright 1.66.1 y descarga su
Chromium con `--only-shell`. Si esa versión ya está, no hace nada. Ni
`iris_web.py` ni sus pruebas instalan o descargan nada: si falta Playwright,
el programa sale con `1` y remite a `IRIS/web/instalar.sh`.

### Uso

```bash
"$HOME/.blackfactory/iris/venv/bin/python" IRIS/web/iris_web.py \
    <url o archivo html> <carpeta de salida> --project <nombre> --surface <nombre> \
    [--width 1440] [--height 1000] [--scale 1] [--storage-state <archivo>] [--timeout 30]
```

Códigos de salida: `0` capturada, `1` error, `2` uso incorrecto. La carpeta de
salida no debe existir: si existe, es un error y no se toca. `surface` es el
nombre recibido, nunca la dirección.

Protecciones:

- Solo se abren archivos locales y direcciones `http`/`https` de `127.0.0.1`,
  `localhost` o `[::1]`. Cualquier otra se rechaza antes de abrir el navegador.
  Los recursos secundarios de otros dominios (fuentes, hojas de estilo) sí se
  cargan.
- Toda petición que no sea `GET` o `HEAD` se bloquea y hace fallar la captura;
  el mensaje da el método y la ruta sin parámetros.
- Una respuesta HTTP de 400 o más es un error.
- Si la dirección final es distinta de la pedida (una redirección a otro
  origen, a otra ruta o a la pantalla de acceso), es un error y el mensaje
  nombra ambas sin parámetros. Así no se captura por error la pantalla de
  acceso.
- Antes de capturar: movimiento reducido, animaciones y cursor de texto
  desactivados y fuentes cargadas. El árbol se recoge antes y después de la
  imagen; si difiere, se reintenta hasta `--timeout` y después es un error.
  Un árbol sin nodos también es un error.

### Sesión (`--storage-state`)

Para las páginas que piden acceso, `--storage-state` recibe un archivo de
sesión de Playwright (cookies y `localStorage`, el que produce
`context.storage_state(path=...)`). Su ruta y su contenido no aparecen en la
salida, en los mensajes ni en `meta.json`. Si la sesión no vale y la página
redirige al acceso, la captura falla en lugar de entregar la pantalla de
acceso.

**El archivo de sesión es una credencial**: guárdalo fuera de cualquier
repositorio (nunca en este, que es público, ni en el del proyecto) y bórralo
cuando ya no haga falta.

### Límites

- No se recorre el interior de los iframes: cada iframe es un nodo `graphic`.
- Se captura solo la ventana visible, no la página completa; lo que queda
  fuera de la ventana no entra en `tree.json`.
- El texto visible de la pantalla se copia a `tree.json` (hasta 200 caracteres
  por nodo), y la imagen lo muestra todo. El valor escrito en los campos nunca
  se copia.
- La comprobación de la dirección final se hace tras la navegación: una
  redirección del servidor ya se ha seguido cuando se detecta, pero nunca se
  entrega su captura.

**Datos reales:** una captura de una pantalla con datos reales contiene esos
datos (en `screen.png` y en el texto de `tree.json`) y debe tratarse como
ellos. No la subas a este repositorio público ni a ningún sitio donde esos
datos no puedan estar.

### Pruebas

```bash
IRIS_WEB_OBLIGATORIO=1 "$HOME/.blackfactory/iris/venv/bin/python" -B -m unittest \
    discover -s IRIS/web -p "test_*.py"
```

Usan solo páginas inventadas escritas en una carpeta temporal. `SinNavegador`
no abre el navegador; `ConNavegador` captura páginas con Chromium (y pasa una
por `ink`, `grid` y `phi` de `iris-optics`, compilado en la carpeta temporal);
`ConServidor` usa un `http.server` local para la redirección al acceso, el
HTTP 404, el POST automático bloqueado y la sesión. Sin
`IRIS_WEB_OBLIGATORIO=1`, las pruebas con navegador se omiten y dicen el
motivo; con ella, la falta de Playwright es un fallo.

## Datos de prueba de `iris-optics`

`testdata/` solo contiene imágenes sintéticas. El caso `ink_720` es del banco de
I2: 30 nodos con verdad exacta, incluidos los 6 pares APCA publicados. Los
casos `ssim_*` se recortaron de él, y su oráculo es scikit-image 0.26.0. Ninguna
captura ni recurso gráfico de the-game entra en el repo.
