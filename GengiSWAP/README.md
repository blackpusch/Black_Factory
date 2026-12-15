# GengiSWAP

## Overview
Deterministic task execution engine and protocol suite for Black Factory. GengiSWAP coordinates Chef, Preparador, and Auditor roles through structured task artifacts, immutable logs, and Go-based ring state management.

## QA timeout
The default runner gives each QA command 15 minutes (`ring.QATimeout`). Only when its own timeout expires does `ShellRunner` set `ring.Evidence.TimedOut` to `true` (`"timed_out": true` in JSON). It records exit code `-1` and appends a message starting with `ring.TimeoutMarker` to the captured output. A command that prints the same text leaves `TimedOut` false, so the JSON omits the field.

## Subdirectories & Boundaries
- engine: [./engine/README.md](./engine/README.md) - Deterministic Go engine and CLI (`gengis.exe`) implementing scope enforcement, QA gates, and workspace lifecycle.
- templates: [./templates/README.md](./templates/README.md) - Canonical task templates (`auditoria_e2e`, `mapeo_estatico`, `correccion_hallazgos`, `modulo_nuevo`).
