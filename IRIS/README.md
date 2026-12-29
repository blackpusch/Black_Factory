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
| IW2. Capturas en cada tarea (bloque `iris` de `.blackfactory.json`) | hecho |
| IW3. Revisores que ven la captura y la comparan con las maestras | hecho |
| Otros navegadores (p. ej. ego-lite) con el mismo recolector | pendiente |

Si la tarea incluye capturas en `iris/`, [`4_Revisores`](../4_Revisores/README.md#medición-óptica-iris)
guarda las mediciones en `packet.json` y las resume en `packet.md`.
Al comprobar la revisión, `6_Filtro_de_Riesgo` recalcula las mediciones y
rechaza el paquete si difieren de las guardadas.

## Capturas en cada tarea (IW2)

Con el bloque `iris` en el `.blackfactory.json` de la rama base, el
Orquestador captura con `iris_web.py` cada pantalla que exige el cambio, sobre
el HEAD revisado y antes de los revisores, y `4_Revisores` no genera el paquete
sin esas capturas (BCSX-R27). Sin el bloque, nada cambia. Ejemplo genérico
(todo inventado):

```json
{
  "iris": {
    "server": ["node", "muestra/servidor.js"],
    "ready": "/salud",
    "start_timeout_seconds": 60,
    "screens": [
      { "name": "inicio", "path": "/", "files": ["web/inicio.html", "web/estilos/*.css"] }
    ],
    "no_screen": [
      { "files": ["web/correo/*.html"], "reason": "plantillas de correo, sin pantalla en el navegador" }
    ]
  }
}
```

`width` y `height` (200–4000, por defecto 1440×1000) se pasan a `--width` y
`--height`; `name` es el `--surface` y cumple `^[a-z0-9][a-z0-9-]{0,59}$`:
empieza por letra o número, porque un nombre como `-inicio` lo tomaría el
programa de captura por una opción. Detalles de cada campo en
[Orchestrator](../Orchestrator/README.md#capturas-de-iris-en-cada-tarea-iris).
Las capturas quedan en `<tarea>/iris/<name>/`, atadas al commit por
`<tarea>/iris.json` (SHA-256 de los tres archivos), y las anteriores en
`<tarea>/iris-anteriores/<commit corto>/`. Con pantallas exigidas, el paquete
de revisión comprueba las huellas de todas las pantallas de `iris.json`, no
solo de las exigidas, y se detiene si `<tarea>/iris/` tiene una captura que
`iris.json` no nombra (detalles en
[4_Revisores](../4_Revisores/README.md)). Sin pantallas exigidas, las
capturas puestas a mano siguen funcionando como antes.

### Servidor de muestra

El proyecto escribe un servidor solo para IRIS, que el Orquestador arranca en
el worktree de la tarea con el entorno filtrado. Requisitos:

- escuchar **solo en `127.0.0.1`**, en el puerto que recibe en `IRIS_PORT`
  (libre y distinto en cada captura; nunca uno fijo). `ready` debe responder
  `200` antes de `start_timeout_seconds`;
- servir **datos inventados**, **sin base de datos real** ni servicios con
  datos reales. Si una pantalla pide sesión, la resuelve el propio servidor
  con datos de prueba: Black Factory no maneja claves, cookies ni sesiones;
- **no escribir en el repositorio**: el worktree debe seguir limpio y en el
  mismo commit después de detenerlo. Si no, la captura falla nombrando los
  archivos, que no se borran ni se revierten;
- **no separar a sus hijos de su grupo de procesos** (sin `setsid`, `nohup` ni
  demonios): el grupo entero se detiene siempre, también ante un error o una
  cancelación, pero un hijo separado queda fuera.

**Límite en Windows:** la parada usa `taskkill /T /F` sobre el proceso
principal; si este ya terminó y dejó hijos vivos, puede que no se encuentren y
sigan en marcha. En Unix se cierra el grupo entero. Las pruebas que dependen de
`sh`, señales o grupos de procesos se omiten en Windows.

### Bloqueos y qué hacer

- **`IRIS: interfaz sin pantalla declarada: <archivos>`**: un archivo de
  interfaz no lo cubre ninguna pantalla ni lo exime `no_screen`. Declara su
  pantalla (o su exención con motivo) en la rama base. Si se detectó antes de
  construir, por una ruta concreta del documento, `bf resume <registro>`
  repite la comprobación. Si se detectó en los archivos construidos, la tarea
  queda `incomplete` y hace falta una corrida nueva, porque la tarea usa la
  configuración de su commit base.
- **`IRIS: no se pudo capturar la pantalla <name>: <motivo>`**: el servidor
  terminó antes, `ready` no respondió `200` a tiempo, `iris_web.py` salió con
  error (por ejemplo, falta `IRIS/web/instalar.sh`) o el worktree cambió. La
  tarea queda `incomplete`, sin revisores, con el final de la salida
  redactado. Corrige la causa y ejecuta `bf resume <registro>`; con el mismo
  commit y las mismas huellas, la captura se reutiliza.

**Antes de activar el bloque**, declara en `screens` (o exime en `no_screen`)
todas las pantallas que el proyecto ya usa: desde ese commit, toda tarea que
toque un archivo de interfaz sin pantalla se detiene.

## Revisores que ven (IW3)

Con pantallas exigidas por el bloque `iris`, los revisores `ui` y `ux` reciben
las imágenes y deben demostrar que las ven (BCSX-R28). Lo medible lo mide
`iris-optics`; el modelo lo confirma con la vista y juzga lo que no se puede
medir.

> **Las capturas se envían a los proveedores de los modelos.** La captura, la
> lámina de piezas y las maestras salen del equipo hacia el proveedor de cada
> revisor. Por eso solo deben contener **datos inventados**: nunca nombres,
> cuentas ni datos reales.

**El criterio.** Tres defectos hacen rechazar una pantalla: desalineación,
iconos genéricos y falta de sincronía entre pantallas. Introducidos o empeorados
por la tarea son `P1`; si ya estaban, `P3`. El texto completo está en
[`ui.md`](../4_Revisores/reviewers/ui.md); [`ux.md`](../4_Revisores/reviewers/ux.md)
solo comprueba que se entienden el estado, los textos y la acción principal. La
proporción áurea nunca es un hallazgo por sí sola.

### Pantallas maestras (`iris_maestras/`)

Una maestra es una pantalla aprobada que sirve de referencia para la sincronía.
Cada una es una carpeta `iris-capture/1` en la raíz del repositorio del
proyecto:

```text
iris_maestras/
├── inicio/     screen.png · tree.json · meta.json
└── ajustes/    screen.png · tree.json · meta.json
```

- Se leen **siempre del commit base** de la tarea, nunca de su rama.
- Con cada captura se entregan hasta dos: primero la que se llama igual que la
  pantalla y después las demás por orden alfabético.
- Se validan todas, no solo las elegidas. Una inválida detiene el paquete con
  `IRIS: pantalla maestra inválida`: falta un archivo, la captura no cumple el
  contrato, los archivos están sueltos en `iris_maestras/`, hay un enlace
  simbólico o dos nombres solo difieren en mayúsculas.
- Sin ninguna maestra, los revisores comparan entre sí las pantallas de la tarea
  y el filtro de riesgo exige revisión humana con `IRIS: no hay pantalla maestra
  aprobada; una persona debe mirar la captura`.

**Cómo aprobar una maestra:**

1. Elige una captura terminada, hecha con datos inventados:
   `<tarea>/iris/<name>/`, o una hecha con `iris_web.py`. Mírala: será la vara
   con la que se midan las demás.
2. Copia sus tres archivos, sin cambiarlos, a `iris_maestras/<name>/`, con el
   mismo nombre que la pantalla, en una tarea cuyo `covers_paths` incluya
   `iris_maestras/`.
3. El filtro de riesgo lleva esa tarea a revisión humana con `IRIS: la tarea
   cambia la carpeta iris_maestras; una persona debe aprobar la referencia`. La
   persona mira la imagen y aprueba con `gate approve`.
4. La maestra vale para las tareas cuyo commit base ya la contiene. **Una tarea
   no aprueba su propia referencia.**

Cambiar o borrar una maestra sigue el mismo camino. Si el repositorio es
público, la maestra también lo será.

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

### Privacidad y CSP de la página

- **Lo que no se copia.** El valor de un campo nunca llega a `tree.json`,
  `meta.json`, la salida ni los mensajes. Es campo todo lo que permite
  escribir o elegir (`input` que no es un botón nativo, `textarea`, `select`,
  elementos editables), aunque lleve `role="button"` u otro rol, y también lo
  que tiene un rol ARIA de campo (`textbox`, `combobox`, `listbox`,
  `searchbox`, `spinbutton`), que sale como `textbox` sin texto. Las casillas, los botones
  de opción y los controles de rango no copian texto. La etiqueta de un botón
  (o de un enlace con fondo o borde) nunca incluye el contenido de un campo que
  tenga dentro: sale del texto visible de fuera del campo o, si no queda
  ninguno, de su `aria-label`. Ante la duda no se copia texto.
- **La imagen sí muestra lo visible.** `screen.png` es la pantalla tal como se
  ve, valores escritos incluidos. Por eso las capturas se hacen solo con datos
  inventados (ver «Datos reales» más abajo).
- **CSP.** La política de seguridad de contenidos (CSP) de la página nunca se
  desactiva: Chromium se abre sin `bypass_csp`. El estilo que quita
  transiciones y oculta el cursor se aplica con una hoja construida
  (`CSSStyleSheet`) que se añade a las que ya tenga la página en
  `document.adoptedStyleSheets`, sin sustituirlas; funciona también con
  `default-src 'none'` y con `require-trusted-types-for 'script'`. Si no se
  puede aplicar, la captura falla con un mensaje claro. Un recurso que la CSP
  de la página bloquea (una imagen, una fuente, una hoja de estilo) tampoco se
  carga en la captura: se ve como la vería una persona.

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
HTTP 404, el POST automático bloqueado, la sesión y la CSP de la página. Sin
`IRIS_WEB_OBLIGATORIO=1`, las pruebas con navegador se omiten y dicen el
motivo; con ella, la falta de Playwright es un fallo.

## Datos de prueba de `iris-optics`

`testdata/` solo contiene imágenes sintéticas. El caso `ink_720` es del banco de
I2: 30 nodos con verdad exacta, incluidos los 6 pares APCA publicados. Los
casos `ssim_*` se recortaron de él, y su oráculo es scikit-image 0.26.0. Ninguna
captura ni recurso gráfico de otro proyecto entra en el repo.
