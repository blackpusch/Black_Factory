# Checklist de Go (revisores de calidad y seguridad)

Complementa tu rol cuando el diff toca archivos `.go`. Igual que el resto de
tu revisión: **solo lo introducido o empeorado por el diff**, y cada hallazgo
con su escenario de fallo concreto. Nada de estilo: gofmt, nombres, longitud
de funciones o cobertura no son hallazgos.

## Calidad

- **Errores:** un `err` ignorado (`_ =` o sin comprobar) en una operación que
  puede fallar; errores devueltos sin contexto que impiden saber dónde fallaron
  (se envuelven con `fmt.Errorf("…: %w", err)`); `%v` donde el llamador
  necesita `errors.Is`/`errors.As` (rompe la cadena).
- **Concurrencia:** estado compartido entre goroutines sin mutex ni canal;
  goroutines sin forma de terminar (fuga); `sync.WaitGroup.Add` dentro de la
  goroutine. Si el diff añade concurrencia, los tests deberían poder
  ejecutarse con `-race`.
- **Context:** llamadas de red, a procesos o a BD sin `context.Context` o sin
  timeout; `context.Background()` donde había un `ctx` disponible;
  `cancel` que no se llama (`defer cancel()`).
- **Recursos:** `Close` ausente (archivos, cuerpos HTTP, filas de BD) o
  `defer Close()` dentro de un bucle largo.
- **Interfaces:** interfaces nuevas definidas donde se implementan y no donde
  se usan, o con un único implementador sin motivo (YAGNI).
- **Tests:** el test nuevo comprueba el criterio de aceptación y puede fallar;
  los casos límite (nil, vacío, cero, error) que el diff introduce están
  cubiertos (una tabla de casos suele ser lo natural).

## Seguridad

- **Comandos:** `exec.Command("sh", "-c", …)` con datos no confiables
  (inyección); se pasan argumentos como lista.
- **Rutas:** `filepath.Join` con entrada externa sin comprobar que el
  resultado sigue dentro del directorio base (path traversal, `..`).
- **SQL:** consultas construidas con `fmt.Sprintf` o concatenación en vez de
  parámetros.
- **Secretos:** credenciales en el código; secretos leídos de entorno sin
  validar su presencia al arrancar; secretos en logs o mensajes de error.
- **HTTP:** `http.Client` o servidor sin timeouts; cuerpos leídos sin límite
  (`io.LimitReader`).
- **TLS:** `tls.Config{InsecureSkipVerify: true}` (o certificados sin verificar de otra forma) fuera de pruebas: permite suplantar al servidor (MITM).
- **unsafe:** uso del paquete `unsafe` sin una justificación escrita junto al código (por qué hace falta y qué invariante lo hace seguro).

---
Adaptado de las reglas `rules/golang` y `rules/common` de ECC
(https://github.com/affaan-m/ECC, licencia MIT, © 2026 Affaan Mustafa),
filtradas a lo material.
