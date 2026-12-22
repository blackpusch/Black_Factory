# BASTION-CORE: el núcleo de seguridad de Black Factory

BASTION suma escáneres de seguridad open source al ciclo de cada tarea
(BCSX-R19). El paquete de revisión aplica estos umbrales en modo diferencial.

| Herramienta | Versión fija | Qué busca | Grave (HITL) |
|---|---|---|---|
| gitleaks | 8.30.1 | secretos (claves de API, contraseñas) | todo hallazgo |
| opengrep | 2.1.0 | fallos de seguridad en el código, con las reglas locales de [`pkg/bfcore/bastion/opengrep.yaml`](../pkg/bfcore/bastion/opengrep.yaml) | `ERROR` nuevo |
| trivy | 0.77.0 | dependencias vulnerables e IaC (Dockerfile, Terraform, Kubernetes…) | `CRITICAL` y `HIGH` nuevos |

Nuclei y ZAP quedan fuera porque atacan servicios vivos.

## Cómo funciona

- **Activación por repositorio:** solo actúa si el `.blackfactory.json` del
  commit base declara `"bastion": true`. Ninguna bandera de la CLI lo activa ni
  lo apaga.
- **Qué escanea:** al construir el paquete de revisión (`4_Revisores`), copia
  **solo los archivos cambiados** de la tarea, con su contenido actual, a una
  carpeta temporal y pasa por ella las tres herramientas. No usa la red:
  opengrep usa reglas incrustadas en BF, nunca `--config auto`, y trivy usa su
  base de datos local.
- **Dónde aparecen los hallazgos:** en la sección «BASTION» de `packet.md`, que
  lee el revisor de seguridad, y en `packet.json`. **Nunca se copia el valor de
  un secreto**: gitleaks corre con `--redact` y solo se guarda su descripción.
- **El gate:** como no se fía de `packet.json`, recalcula el paquete. Un
  hallazgo grave da el motivo de HITL «BASTION, hallazgos graves de seguridad»,
  en cualquier nivel. Los demás hallazgos van como notas, que no bloquean.
- **Fallo cerrado:** si BASTION está activo y falta una herramienta, su versión
  no es la fijada o su salida es ilegible, el paquete y el gate se detienen con
  un error que remite a `instalar.sh`.

## Modo diferencial frente a BaseCommit

`RunBastionDiff` escanea cada archivo cambiado completo. Si encuentra
hallazgos, vuelve a escanear en otra carpeta temporal solo los archivos
afectados que existían en el commit registrado en `build.json` como
`base_commit`. Sin hallazgos se ahorra la lectura de la base. Si falta la ruta
en la base, todos los hallazgos de ese archivo cuentan como nuevos.

La comparación usa la herramienta, la regla y la ruta. La huella de opengrep
incluye además el mensaje normalizado y el texto normalizado de la línea
marcada en cada versión del archivo. Se eliminan los espacios de los extremos,
se reducen los grupos de espacios en blanco a uno y se recorta el texto a 200
caracteres. Si falta el número de línea o está fuera de rango, se usa el texto
vacío. Mover la línea dentro del archivo o cambiar solo los espacios repetidos
conserva la huella. Si cambia el texto normalizado, un `ERROR` cuenta como
nuevo y exige HITL aunque la regla devuelva el mismo mensaje.

Cada aparición en la base cubre una sola aparición actual. Por ejemplo, si una
vulnerabilidad `HIGH` de trivy aparecía una vez en `go.sum` y ahora aparece
dos veces, la primera queda como nota y la segunda exige HITL.

El paquete muestra `[preexistente]` en `packet.md` y guarda
`"preexisting": true` y `"grave": false` en `packet.json` para las
coincidencias de opengrep y trivy. El filtro las muestra como notas, por
ejemplo `BASTION (preexistente, high): trivy CVE-1 en go.sum`.
**Todo secreto de gitleaks exige HITL**, incluso si ya estaba en la base.
Siempre conserva la marca de grave y queda sin la de preexistente.

El carril corto sigue usando `RunBastion` sin comparación con la base.

## Instalación (la hace la persona, una vez)

```bash
BASTION/instalar.sh        # descarga las tres herramientas y la base de trivy en ~/.blackfactory/bastion
BASTION/instalar.sh --db   # actualiza solo la base de vulnerabilidades de trivy
```

El script descarga de las releases oficiales de GitHub y comprueba el SHA-256 de
cada archivo, el que GitHub calcula del archivo publicado y que va fijo en el
script. Si no coincide, no instala nada. `BF_BASTION_BIN` cambia la carpeta de
los binarios.

**Cuándo actualizar la base de trivy:** con `--db`, entre tareas y no a mitad de
una. Si la base cambia entre el paquete y el gate, los hallazgos pueden cambiar,
y el gate exige repetir la revisión.

`instalar.sh` solo funciona en macOS. El código de BF funciona en cualquier
plataforma si las herramientas están en `BF_BASTION_BIN`.
