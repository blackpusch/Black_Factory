# BASTION-CORE: el núcleo de seguridad de Black Factory

BASTION suma escáneres de seguridad open source al ciclo de cada tarea
(BCSX-R19). La v0 es el stack mínimo que decidió el autor:

| Herramienta | Versión fija | Qué busca | Grave (HITL) |
|---|---|---|---|
| gitleaks | 8.30.1 | secretos (claves de API, contraseñas) | todo hallazgo |
| opengrep | 2.1.0 | fallos de seguridad en el código, con las reglas locales de [`pkg/bfcore/bastion/opengrep.yaml`](../pkg/bfcore/bastion/opengrep.yaml) | severidad `ERROR` |
| trivy | 0.77.0 | dependencias vulnerables e IaC (Dockerfile, Terraform, Kubernetes…) | `CRITICAL` y `HIGH` |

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

## Límites de la v0

- Se escanea el archivo cambiado entero, no solo las líneas añadidas, así que un
  fallo que ya existía en ese archivo también aparece.
- Las vulnerabilidades de trivy se refieren al lockfile cambiado, incluidas las
  que ya estaban antes de la tarea.
- Solo macOS para `instalar.sh`. El código de BF funciona en cualquier
  plataforma si las herramientas están en `BF_BASTION_BIN`.
