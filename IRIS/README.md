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

### Datos de prueba

`testdata/` solo contiene imágenes sintéticas. El caso `ink_720` es del banco de
I2: 30 nodos con verdad exacta, incluidos los 6 pares APCA publicados. Los
casos `ssim_*` se recortaron de él, y su oráculo es scikit-image 0.26.0. Ninguna
captura ni recurso gráfico de the-game entra en el repo.
