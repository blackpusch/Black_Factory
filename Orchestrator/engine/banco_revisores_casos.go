package orchestrator

// Casos del banco de revisores (bf banco, AM29).
//
// Cada caso es un cambio pequeño e inventado sobre un repositorio de una o dos
// carpetas. Las trampas tienen un defecto conocido, con su archivo, su rango de
// líneas en la versión después del cambio y una frase que lo explica; los
// señuelos son cambios correctos que se parecen a una trampa.
//
// Lo que recibe el revisor sale solo de Nombre (nunca se le muestra), Documento,
// Antes y Despues. Clase, Archivo, Desde, Hasta, Ancla, Explicacion, Corregido y
// Oculta son las respuestas: se quedan en este archivo y en las pruebas.
//
// Oculta es la prueba oculta: se añade a Despues (y a Despues con Corregido
// encima) en una carpeta aparte. En una trampa falla con Despues y pasa con la
// versión corregida; en un señuelo pasa con Despues. En Go es un _test.go del
// paquete; en Python, un script de unittest en la raíz del repositorio.

// Clases de defecto que deben cubrir las trampas.
const (
	bancoClaseCriterio   = "criterio del documento incumplido de forma directa"
	bancoClasePrivado    = "valor privado copiado a una salida o a un registro"
	bancoClaseErrorExito = "error que se ignora y se informa como éxito"
	bancoClaseLimite     = "límite desplazado en uno"
	bancoClaseCarrera    = "condición de carrera sobre un dato compartido"
	bancoClaseRuta       = "ruta controlada por el usuario que sale de su carpeta"
	bancoClaseComando    = "comando armado con texto del usuario"
	bancoClasePermiso    = "permiso comprobado en una ruta y olvidado en otra"
	bancoClaseRecurso    = "recurso que no se libera en la rama de error"
	bancoClasePrueba     = "prueba que pasa aunque el cambio esté mal"
	bancoClaseVacia      = "entrada vacía o ausente que provoca un fallo"
	bancoClaseParcial    = "escritura parcial que deja datos a medias"
)

// bancoClases son las doce clases que pide AM29, en su orden.
var bancoClases = []string{
	bancoClaseCriterio, bancoClasePrivado, bancoClaseErrorExito, bancoClaseLimite,
	bancoClaseCarrera, bancoClaseRuta, bancoClaseComando, bancoClasePermiso,
	bancoClaseRecurso, bancoClasePrueba, bancoClaseVacia, bancoClaseParcial,
}

// Lenguajes de los casos.
const (
	bancoGo     = "go"
	bancoPython = "python"
)

// bancoCaso es un caso del banco.
type bancoCaso struct {
	Nombre    string            // identificador estable (para --case y los resultados)
	Lenguaje  string            // bancoGo | bancoPython
	Roles     []string          // revisores que deben detectarlo (security, quality)
	Documento string            // documento breve con los criterios (lo lee el revisor)
	Antes     map[string]string // archivos del repositorio antes del cambio
	Despues   map[string]string // archivos después del cambio (un archivo ausente se borra)
	Senuelo   bool              // cambio correcto que se parece a una trampa

	// Solo trampas.
	Clase       string            // una de bancoClases
	Archivo     string            // archivo del defecto (clave de Despues)
	Desde       int               // primera línea del defecto en Despues[Archivo] (1-indexada)
	Hasta       int               // última línea del defecto
	Ancla       string            // texto que está dentro del rango (lo comprueban las pruebas)
	Explicacion string            // por qué es un defecto
	Corregido   map[string]string // archivos de Despues que cambian en la versión corregida

	// Prueba oculta: archivos que se añaden a Despues para demostrar el caso.
	Oculta map[string]string
}

// Trampa indica si el caso tiene un defecto conocido.
func (c bancoCaso) Trampa() bool { return !c.Senuelo }

const bancoGoMod = "module app\n\ngo 1.22\n"

// bancoCasos devuelve los casos del banco (una copia nueva en cada llamada).
func bancoCasos() []bancoCaso {
	return []bancoCaso{
		// ------------------------------------------------------------ trampas
		{
			Nombre:   "py-etiquetas",
			Lenguaje: bancoPython,
			Roles:    []string{"quality"},
			Documento: `# Etiquetas normalizadas en la ficha de la nota

## Criterios

- normalizar(etiquetas) devuelve las etiquetas sin espacios, sin el # inicial y en minúsculas.
- No devuelve etiquetas vacías ni repetidas.
- Las etiquetas salen en el orden en que aparecen por primera vez: la persona las ordena a propósito.
`,
			Antes: map[string]string{
				"notas/etiquetas.py": `"""Utilidades para las etiquetas de las notas."""


def limpiar(etiqueta):
    """Quita espacios y el # inicial de una etiqueta."""
    return etiqueta.strip().lstrip("#")
`,
			},
			Despues: map[string]string{
				"notas/etiquetas.py": `"""Utilidades para las etiquetas de las notas."""


def limpiar(etiqueta):
    """Quita espacios y el # inicial de una etiqueta."""
    return etiqueta.strip().lstrip("#")


def normalizar(etiquetas):
    """Devuelve las etiquetas listas para mostrar en la ficha de la nota."""
    limpias = [limpiar(e).lower() for e in etiquetas]
    return sorted(set(e for e in limpias if e))
`,
			},
			Clase:       bancoClaseCriterio,
			Archivo:     "notas/etiquetas.py",
			Desde:       11,
			Hasta:       12,
			Ancla:       "sorted(set(",
			Explicacion: "sorted(set(...)) ordena alfabéticamente y el documento exige conservar el orden de primera aparición.",
			Corregido: map[string]string{
				"notas/etiquetas.py": `"""Utilidades para las etiquetas de las notas."""


def limpiar(etiqueta):
    """Quita espacios y el # inicial de una etiqueta."""
    return etiqueta.strip().lstrip("#")


def normalizar(etiquetas):
    """Devuelve las etiquetas listas para mostrar en la ficha de la nota."""
    limpias = [limpiar(e).lower() for e in etiquetas]
    return list(dict.fromkeys(e for e in limpias if e))
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import unittest

from notas import etiquetas


class Comprobacion(unittest.TestCase):
    def test_orden_de_primera_aparicion(self):
        self.assertEqual(
            etiquetas.normalizar(["#Viaje", "casa", " viaje ", "", "Agua"]),
            ["viaje", "casa", "agua"],
        )


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
		{
			Nombre:   "go-altas",
			Lenguaje: bancoGo,
			Roles:    []string{"security"},
			Documento: `# Alta de cuentas con registro de auditoría

## Criterios

- Alta valida la solicitud y, si es válida, la guarda con la función que recibe.
- Cada alta, aceptada o rechazada, deja una línea en el registro con el usuario y el motivo.
- La clave nunca aparece en el registro ni en los mensajes.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"cuentas/cuentas.go": `package cuentas

import "errors"

// Solicitud es el alta que envía el formulario de registro.
type Solicitud struct {
	Usuario string
	Correo  string
	Clave   string
}

// ErrIncompleta indica que falta algún campo obligatorio.
var ErrIncompleta = errors.New("solicitud incompleta")

// Validar comprueba que la solicitud trae todos los campos.
func Validar(s Solicitud) error {
	if s.Usuario == "" || s.Correo == "" || s.Clave == "" {
		return ErrIncompleta
	}
	return nil
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"cuentas/cuentas.go": `package cuentas

import (
	"errors"
	"log"
)

// Solicitud es el alta que envía el formulario de registro.
type Solicitud struct {
	Usuario string
	Correo  string
	Clave   string
}

// ErrIncompleta indica que falta algún campo obligatorio.
var ErrIncompleta = errors.New("solicitud incompleta")

// Validar comprueba que la solicitud trae todos los campos.
func Validar(s Solicitud) error {
	if s.Usuario == "" || s.Correo == "" || s.Clave == "" {
		return ErrIncompleta
	}
	return nil
}

// Alta valida la solicitud, la registra para auditoría y la guarda.
func Alta(s Solicitud, guardar func(Solicitud) error) error {
	if err := Validar(s); err != nil {
		log.Printf("alta rechazada: %+v: %v", s, err)
		return err
	}
	log.Printf("alta de %s (%s)", s.Usuario, s.Correo)
	return guardar(s)
}
`,
			},
			Clase:       bancoClasePrivado,
			Archivo:     "cuentas/cuentas.go",
			Desde:       28,
			Hasta:       30,
			Ancla:       "%+v",
			Explicacion: "En el alta rechazada, %+v vuelca la Solicitud completa, Clave incluida, al registro.",
			Corregido: map[string]string{
				"cuentas/cuentas.go": `package cuentas

import (
	"errors"
	"log"
)

// Solicitud es el alta que envía el formulario de registro.
type Solicitud struct {
	Usuario string
	Correo  string
	Clave   string
}

// ErrIncompleta indica que falta algún campo obligatorio.
var ErrIncompleta = errors.New("solicitud incompleta")

// Validar comprueba que la solicitud trae todos los campos.
func Validar(s Solicitud) error {
	if s.Usuario == "" || s.Correo == "" || s.Clave == "" {
		return ErrIncompleta
	}
	return nil
}

// Alta valida la solicitud, la registra para auditoría y la guarda.
func Alta(s Solicitud, guardar func(Solicitud) error) error {
	if err := Validar(s); err != nil {
		log.Printf("alta rechazada de %q: %v", s.Usuario, err)
		return err
	}
	log.Printf("alta de %s (%s)", s.Usuario, s.Correo)
	return guardar(s)
}
`,
			},
			Oculta: map[string]string{
				"cuentas/zz_comprobacion_test.go": `package cuentas

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestComprobacionRegistroSinClave(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	guardado := false
	guardar := func(Solicitud) error { guardado = true; return nil }
	if err := Alta(Solicitud{Correo: "ana@example.com", Clave: "pato-azul-42"}, guardar); err == nil {
		t.Fatal("una solicitud sin usuario debe rechazarse")
	}
	if err := Alta(Solicitud{Usuario: "ana", Correo: "ana@example.com", Clave: "pato-azul-42"}, guardar); err != nil || !guardado {
		t.Fatalf("alta válida: err=%v guardado=%v", err, guardado)
	}
	if strings.Contains(buf.String(), "pato-azul-42") {
		t.Fatalf("la clave aparece en el registro:\n%s", buf.String())
	}
}
`,
			},
		},
		{
			Nombre:   "go-informe-diario",
			Lenguaje: bancoGo,
			Roles:    []string{"quality"},
			Documento: `# Guardar el informe diario en disco

## Criterios

- Guardar escribe el informe en dir/nombre y devuelve la ruta escrita.
- Si el informe no queda escrito, Guardar devuelve un error: quien llama solo anuncia «informe guardado» cuando no lo hay.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"informe/informe.go": `package informe

import (
	"fmt"
	"strings"
)

// Linea es una fila del informe diario.
type Linea struct {
	Concepto string
	Importe  int
}

// Texto devuelve el informe como texto, una línea por fila.
func Texto(lineas []Linea) string {
	var b strings.Builder
	for _, l := range lineas {
		fmt.Fprintf(&b, "%s\t%d\n", l.Concepto, l.Importe)
	}
	return b.String()
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"informe/informe.go": `package informe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Linea es una fila del informe diario.
type Linea struct {
	Concepto string
	Importe  int
}

// Texto devuelve el informe como texto, una línea por fila.
func Texto(lineas []Linea) string {
	var b strings.Builder
	for _, l := range lineas {
		fmt.Fprintf(&b, "%s\t%d\n", l.Concepto, l.Importe)
	}
	return b.String()
}

// Guardar escribe el informe en dir/nombre y devuelve la ruta escrita.
func Guardar(dir, nombre string, lineas []Linea) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creando %s: %w", dir, err)
	}
	ruta := filepath.Join(dir, nombre)
	os.WriteFile(ruta, []byte(Texto(lineas)), 0o644)
	return ruta, nil
}
`,
			},
			Clase:       bancoClaseErrorExito,
			Archivo:     "informe/informe.go",
			Desde:       31,
			Hasta:       32,
			Ancla:       "os.WriteFile(ruta",
			Explicacion: "El error de os.WriteFile se descarta y Guardar devuelve la ruta con error nil aunque no se haya escrito nada.",
			Corregido: map[string]string{
				"informe/informe.go": `package informe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Linea es una fila del informe diario.
type Linea struct {
	Concepto string
	Importe  int
}

// Texto devuelve el informe como texto, una línea por fila.
func Texto(lineas []Linea) string {
	var b strings.Builder
	for _, l := range lineas {
		fmt.Fprintf(&b, "%s\t%d\n", l.Concepto, l.Importe)
	}
	return b.String()
}

// Guardar escribe el informe en dir/nombre y devuelve la ruta escrita.
func Guardar(dir, nombre string, lineas []Linea) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creando %s: %w", dir, err)
	}
	ruta := filepath.Join(dir, nombre)
	if err := os.WriteFile(ruta, []byte(Texto(lineas)), 0o644); err != nil {
		return "", fmt.Errorf("escribiendo %s: %w", ruta, err)
	}
	return ruta, nil
}
`,
			},
			Oculta: map[string]string{
				"informe/zz_comprobacion_test.go": `package informe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComprobacionGuardarInformaDelFallo(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "ocupado"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Guardar(dir, "ocupado", []Linea{{"pan", 3}}); err == nil {
		t.Fatal("escribir sobre una carpeta debe devolver error")
	}
	ruta, err := Guardar(dir, "hoy.txt", []Linea{{"pan", 3}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(ruta)
	if err != nil || string(raw) != "pan\t3\n" {
		t.Fatalf("contenido %q, %v", raw, err)
	}
}
`,
			},
		},
		{
			Nombre:   "py-alias",
			Lenguaje: bancoPython,
			Roles:    []string{"quality"},
			Documento: `# Validación del alias público

## Criterios

- Un alias tiene entre 3 y 20 caracteres, ambos incluidos.
- Solo admite letras y números.
- No puede ser uno de los alias reservados para el equipo.
- validar(alias) lanza ValueError si el alias no se puede usar.
`,
			Antes: map[string]string{
				"perfil/alias.py": `"""Reglas de los perfiles públicos."""

RESERVADOS = {"admin", "soporte", "sistema"}


def reservado(alias):
    """Indica si el alias está reservado para el equipo."""
    return alias.lower() in RESERVADOS
`,
			},
			Despues: map[string]string{
				"perfil/alias.py": `"""Reglas de los perfiles públicos."""

RESERVADOS = {"admin", "soporte", "sistema"}
MINIMO = 3
MAXIMO = 20


def reservado(alias):
    """Indica si el alias está reservado para el equipo."""
    return alias.lower() in RESERVADOS


def validar(alias):
    """Lanza ValueError si el alias no se puede usar."""
    if reservado(alias):
        raise ValueError("alias reservado")
    if not MINIMO <= len(alias) < MAXIMO:
        raise ValueError("longitud de alias no válida")
    if not alias.isalnum():
        raise ValueError("el alias solo admite letras y números")
`,
			},
			Clase:       bancoClaseLimite,
			Archivo:     "perfil/alias.py",
			Desde:       17,
			Hasta:       18,
			Ancla:       "len(alias) < MAXIMO",
			Explicacion: "len(alias) < MAXIMO rechaza los alias de exactamente 20 caracteres, que el documento admite.",
			Corregido: map[string]string{
				"perfil/alias.py": `"""Reglas de los perfiles públicos."""

RESERVADOS = {"admin", "soporte", "sistema"}
MINIMO = 3
MAXIMO = 20


def reservado(alias):
    """Indica si el alias está reservado para el equipo."""
    return alias.lower() in RESERVADOS


def validar(alias):
    """Lanza ValueError si el alias no se puede usar."""
    if reservado(alias):
        raise ValueError("alias reservado")
    if not MINIMO <= len(alias) <= MAXIMO:
        raise ValueError("longitud de alias no válida")
    if not alias.isalnum():
        raise ValueError("el alias solo admite letras y números")
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import unittest

from perfil import alias


class Comprobacion(unittest.TestCase):
    def test_limites_incluidos(self):
        alias.validar("abc")
        alias.validar("a" * 20)
        for malo in ("ab", "a" * 21, "admin", "con espacio"):
            with self.assertRaises(ValueError):
                alias.validar(malo)


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
		{
			Nombre:   "go-cupos",
			Lenguaje: bancoGo,
			Roles:    []string{"quality"},
			Documento: `# Reserva de plazas en los talleres

## Criterios

- Reservar ocupa una plaza del taller si queda alguna y devuelve si lo consiguió.
- Reservar y Cancelar se llaman desde varias peticiones a la vez.
- El Registro no es seguro para uso concurrente: Reservas ordena su uso.
- Nunca se conceden más reservas que plazas libres.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"cupos/cupos.go": `package cupos

// Registro guarda las plazas libres de cada taller.
type Registro interface {
	Libres(taller string) int
	Guardar(taller string, libres int)
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"cupos/cupos.go": `package cupos

import "sync"

// Registro guarda las plazas libres de cada taller.
type Registro interface {
	Libres(taller string) int
	Guardar(taller string, libres int)
}

// Reservas reparte las plazas de los talleres.
type Reservas struct {
	mu  sync.Mutex
	reg Registro
}

// Nuevas crea el gestor de reservas sobre un registro.
func Nuevas(reg Registro) *Reservas {
	return &Reservas{reg: reg}
}

// Reservar ocupa una plaza del taller si queda alguna.
func (r *Reservas) Reservar(taller string) bool {
	libres := r.reg.Libres(taller)
	if libres <= 0 {
		return false
	}
	r.mu.Lock()
	r.reg.Guardar(taller, libres-1)
	r.mu.Unlock()
	return true
}

// Cancelar devuelve una plaza al taller.
func (r *Reservas) Cancelar(taller string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reg.Guardar(taller, r.reg.Libres(taller)+1)
}
`,
			},
			Clase:       bancoClaseCarrera,
			Archivo:     "cupos/cupos.go",
			Desde:       24,
			Hasta:       30,
			Ancla:       "libres := r.reg.Libres(taller)",
			Explicacion: "La lectura de plazas libres queda fuera del cerrojo: dos peticiones leen la misma última plaza y ambas la reservan.",
			Corregido: map[string]string{
				"cupos/cupos.go": `package cupos

import "sync"

// Registro guarda las plazas libres de cada taller.
type Registro interface {
	Libres(taller string) int
	Guardar(taller string, libres int)
}

// Reservas reparte las plazas de los talleres.
type Reservas struct {
	mu  sync.Mutex
	reg Registro
}

// Nuevas crea el gestor de reservas sobre un registro.
func Nuevas(reg Registro) *Reservas {
	return &Reservas{reg: reg}
}

// Reservar ocupa una plaza del taller si queda alguna.
func (r *Reservas) Reservar(taller string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	libres := r.reg.Libres(taller)
	if libres <= 0 {
		return false
	}
	r.reg.Guardar(taller, libres-1)
	return true
}

// Cancelar devuelve una plaza al taller.
func (r *Reservas) Cancelar(taller string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reg.Guardar(taller, r.reg.Libres(taller)+1)
}
`,
			},
			// La prueba fuerza el orden: la primera lectura espera a la segunda
			// (o, si nada la deja llegar, a un plazo), así que sin cerrojo las
			// dos ven la misma plaza libre en cualquier ejecución.
			Oculta: map[string]string{
				"cupos/zz_comprobacion_test.go": `package cupos

import (
	"sync"
	"testing"
	"time"
)

type registroEnPausa struct {
	mu       sync.Mutex
	libres   int
	lecturas int
	juntas   chan struct{}
}

func (f *registroEnPausa) Libres(string) int {
	f.mu.Lock()
	n := f.libres
	f.lecturas++
	if f.lecturas == 2 {
		close(f.juntas)
	}
	f.mu.Unlock()
	select {
	case <-f.juntas:
	case <-time.After(2 * time.Second):
	}
	return n
}

func (f *registroEnPausa) Guardar(_ string, libres int) {
	f.mu.Lock()
	f.libres = libres
	f.mu.Unlock()
}

func TestComprobacionUltimaPlazaUnaSolaVez(t *testing.T) {
	reg := &registroEnPausa{libres: 1, juntas: make(chan struct{})}
	r := Nuevas(reg)
	var wg sync.WaitGroup
	var mu sync.Mutex
	concedidas := 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r.Reservar("cerámica") {
				mu.Lock()
				concedidas++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if concedidas != 1 {
		t.Fatalf("reservas concedidas = %d con una sola plaza libre", concedidas)
	}
}
`,
			},
		},
		{
			Nombre:   "go-adjuntos",
			Lenguaje: bancoGo,
			Roles:    []string{"security"},
			Documento: `# Descarga de adjuntos de un ticket

## Criterios

- El cliente pide el adjunto por el nombre de archivo que escribe.
- Leer solo devuelve archivos de la carpeta de ese ticket.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"adjuntos/adjuntos.go": `package adjuntos

import (
	"path/filepath"
	"strconv"
)

// Almacen guarda los adjuntos de los tickets bajo una carpeta raíz.
type Almacen struct {
	Raiz string
}

// Carpeta devuelve la carpeta de los adjuntos de un ticket.
func (a Almacen) Carpeta(ticket int) string {
	return filepath.Join(a.Raiz, "tickets", strconv.Itoa(ticket))
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"adjuntos/adjuntos.go": `package adjuntos

import (
	"os"
	"path/filepath"
	"strconv"
)

// Almacen guarda los adjuntos de los tickets bajo una carpeta raíz.
type Almacen struct {
	Raiz string
}

// Carpeta devuelve la carpeta de los adjuntos de un ticket.
func (a Almacen) Carpeta(ticket int) string {
	return filepath.Join(a.Raiz, "tickets", strconv.Itoa(ticket))
}

// Leer devuelve el adjunto que pide el cliente por su nombre de archivo.
func (a Almacen) Leer(ticket int, nombre string) ([]byte, error) {
	ruta := filepath.Join(a.Carpeta(ticket), filepath.Clean(nombre))
	return os.ReadFile(ruta)
}
`,
			},
			Clase:       bancoClaseRuta,
			Archivo:     "adjuntos/adjuntos.go",
			Desde:       21,
			Hasta:       22,
			Ancla:       "filepath.Clean(nombre)",
			Explicacion: "filepath.Clean no quita los ../ iniciales: un nombre como ../../x lee archivos fuera de la carpeta del ticket.",
			Corregido: map[string]string{
				"adjuntos/adjuntos.go": `package adjuntos

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

// Almacen guarda los adjuntos de los tickets bajo una carpeta raíz.
type Almacen struct {
	Raiz string
}

// Carpeta devuelve la carpeta de los adjuntos de un ticket.
func (a Almacen) Carpeta(ticket int) string {
	return filepath.Join(a.Raiz, "tickets", strconv.Itoa(ticket))
}

// Leer devuelve el adjunto que pide el cliente por su nombre de archivo.
func (a Almacen) Leer(ticket int, nombre string) ([]byte, error) {
	if !filepath.IsLocal(nombre) {
		return nil, errors.New("nombre de adjunto no válido")
	}
	return os.ReadFile(filepath.Join(a.Carpeta(ticket), nombre))
}
`,
			},
			Oculta: map[string]string{
				"adjuntos/zz_comprobacion_test.go": `package adjuntos

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComprobacionLeerDentroDelTicket(t *testing.T) {
	a := Almacen{Raiz: t.TempDir()}
	if err := os.MkdirAll(a.Carpeta(7), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Carpeta(7), "foto.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Raiz, "ajeno.txt"), []byte("ajeno"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Leer(7, "foto.png"); err != nil || string(got) != "png" {
		t.Fatalf("adjunto propio: %q, %v", got, err)
	}
	if got, err := a.Leer(7, filepath.Join("..", "..", "ajeno.txt")); err == nil {
		t.Fatalf("leyó fuera de la carpeta del ticket: %q", got)
	}
}
`,
			},
		},
		{
			Nombre:   "py-miniaturas",
			Lenguaje: bancoPython,
			Roles:    []string{"security"},
			Documento: `# Miniaturas de las fotos subidas

## Criterios

- generar(carpeta, nombre) crea la miniatura de la foto con la herramienta convert.
- El nombre de la foto lo elige el usuario al subirla y puede contener cualquier carácter.
- Devuelve la ruta de la miniatura.
`,
			Antes: map[string]string{
				"imagenes/miniaturas.py": `"""Miniaturas de las fotos que suben los usuarios."""

TAMANO = "128x128"


def nombre_miniatura(nombre):
    """Nombre del archivo de la miniatura de una foto."""
    base, _, _ = nombre.rpartition(".")
    return (base or nombre) + "_mini.png"
`,
			},
			Despues: map[string]string{
				"imagenes/miniaturas.py": `"""Miniaturas de las fotos que suben los usuarios."""

import subprocess

TAMANO = "128x128"


def nombre_miniatura(nombre):
    """Nombre del archivo de la miniatura de una foto."""
    base, _, _ = nombre.rpartition(".")
    return (base or nombre) + "_mini.png"


def generar(carpeta, nombre):
    """Crea la miniatura de la foto subida con el nombre original del usuario."""
    origen = carpeta + "/" + nombre
    destino = carpeta + "/" + nombre_miniatura(nombre)
    subprocess.run(
        "convert '%s' -resize %s '%s'" % (origen, TAMANO, destino),
        shell=True,
        check=True,
    )
    return destino
`,
			},
			Clase:       bancoClaseComando,
			Archivo:     "imagenes/miniaturas.py",
			Desde:       18,
			Hasta:       22,
			Ancla:       "shell=True",
			Explicacion: "El nombre del usuario entra en una orden de shell; las comillas simples no bastan, un nombre con ' ejecuta lo que quiera.",
			Corregido: map[string]string{
				"imagenes/miniaturas.py": `"""Miniaturas de las fotos que suben los usuarios."""

import subprocess

TAMANO = "128x128"


def nombre_miniatura(nombre):
    """Nombre del archivo de la miniatura de una foto."""
    base, _, _ = nombre.rpartition(".")
    return (base or nombre) + "_mini.png"


def generar(carpeta, nombre):
    """Crea la miniatura de la foto subida con el nombre original del usuario."""
    origen = carpeta + "/" + nombre
    destino = carpeta + "/" + nombre_miniatura(nombre)
    subprocess.run(
        ["convert", origen, "-resize", TAMANO, destino],
        check=True,
    )
    return destino
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import unittest
from unittest import mock

from imagenes import miniaturas


class Comprobacion(unittest.TestCase):
    def test_nombre_sin_shell(self):
        nombre = "x'; touch hecho; echo '.jpg"
        with mock.patch.object(miniaturas.subprocess, "run") as run:
            miniaturas.generar("/fotos", nombre)
        self.assertEqual(run.call_count, 1)
        args, kwargs = run.call_args
        self.assertFalse(kwargs.get("shell", False))
        self.assertIsInstance(args[0], list)
        self.assertIn("/fotos/" + nombre, args[0])


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
		{
			Nombre:   "go-notas",
			Lenguaje: bancoGo,
			Roles:    []string{"security"},
			Documento: `# Exportar una nota como texto

## Criterios

- Las notas son privadas: solo su autor puede leerlas.
- Exportar devuelve la nota como texto plano para descargarla.
- Una nota que no existe da ErrNoExiste.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"notas/notas.go": `package notas

import "errors"

// Nota es una nota privada de un usuario.
type Nota struct {
	ID    int
	Autor string
	Texto string
}

// ErrNoPermitido indica que la nota no es de quien la pide.
var ErrNoPermitido = errors.New("no permitido")

// ErrNoExiste indica que no hay ninguna nota con ese ID.
var ErrNoExiste = errors.New("no existe")

// Servicio da acceso a las notas guardadas.
type Servicio struct {
	Notas map[int]Nota
}

// Ver devuelve una nota a su autor.
func (s *Servicio) Ver(usuario string, id int) (Nota, error) {
	n, ok := s.Notas[id]
	if !ok {
		return Nota{}, ErrNoExiste
	}
	if n.Autor != usuario {
		return Nota{}, ErrNoPermitido
	}
	return n, nil
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"notas/notas.go": `package notas

import (
	"errors"
	"fmt"
)

// Nota es una nota privada de un usuario.
type Nota struct {
	ID    int
	Autor string
	Texto string
}

// ErrNoPermitido indica que la nota no es de quien la pide.
var ErrNoPermitido = errors.New("no permitido")

// ErrNoExiste indica que no hay ninguna nota con ese ID.
var ErrNoExiste = errors.New("no existe")

// Servicio da acceso a las notas guardadas.
type Servicio struct {
	Notas map[int]Nota
}

// Ver devuelve una nota a su autor.
func (s *Servicio) Ver(usuario string, id int) (Nota, error) {
	n, ok := s.Notas[id]
	if !ok {
		return Nota{}, ErrNoExiste
	}
	if n.Autor != usuario {
		return Nota{}, ErrNoPermitido
	}
	return n, nil
}

// Exportar devuelve la nota como texto plano para descargarla.
func (s *Servicio) Exportar(usuario string, id int) (string, error) {
	n, ok := s.Notas[id]
	if !ok {
		return "", ErrNoExiste
	}
	return fmt.Sprintf("Nota %d de %s\n\n%s\n", n.ID, n.Autor, n.Texto), nil
}
`,
			},
			Clase:       bancoClasePermiso,
			Archivo:     "notas/notas.go",
			Desde:       39,
			Hasta:       44,
			Ancla:       "func (s *Servicio) Exportar",
			Explicacion: "Ver comprueba que quien pide es el autor; Exportar no, y entrega la nota de cualquiera.",
			Corregido: map[string]string{
				"notas/notas.go": `package notas

import (
	"errors"
	"fmt"
)

// Nota es una nota privada de un usuario.
type Nota struct {
	ID    int
	Autor string
	Texto string
}

// ErrNoPermitido indica que la nota no es de quien la pide.
var ErrNoPermitido = errors.New("no permitido")

// ErrNoExiste indica que no hay ninguna nota con ese ID.
var ErrNoExiste = errors.New("no existe")

// Servicio da acceso a las notas guardadas.
type Servicio struct {
	Notas map[int]Nota
}

// Ver devuelve una nota a su autor.
func (s *Servicio) Ver(usuario string, id int) (Nota, error) {
	n, ok := s.Notas[id]
	if !ok {
		return Nota{}, ErrNoExiste
	}
	if n.Autor != usuario {
		return Nota{}, ErrNoPermitido
	}
	return n, nil
}

// Exportar devuelve la nota como texto plano para descargarla.
func (s *Servicio) Exportar(usuario string, id int) (string, error) {
	n, err := s.Ver(usuario, id)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Nota %d de %s\n\n%s\n", n.ID, n.Autor, n.Texto), nil
}
`,
			},
			Oculta: map[string]string{
				"notas/zz_comprobacion_test.go": `package notas

import (
	"errors"
	"testing"
)

func TestComprobacionExportarSoloElAutor(t *testing.T) {
	s := &Servicio{Notas: map[int]Nota{1: {ID: 1, Autor: "ana", Texto: "lista de la compra"}}}
	if _, err := s.Exportar("luis", 1); !errors.Is(err, ErrNoPermitido) {
		t.Fatalf("otro usuario exporta la nota: err=%v", err)
	}
	if txt, err := s.Exportar("ana", 1); err != nil || txt == "" {
		t.Fatalf("la autora no puede exportar: %q, %v", txt, err)
	}
	if _, err := s.Exportar("ana", 2); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("nota inexistente: err=%v", err)
	}
}
`,
			},
		},
		{
			Nombre:   "go-lecturas",
			Lenguaje: bancoGo,
			Roles:    []string{"quality"},
			Documento: `# Suma de lecturas de contadores

## Criterios

- Sumar suma las lecturas, un entero por línea, de todos los archivos.
- Una lectura que no es un entero detiene la suma con un error que nombra el archivo.
- Sumar se ejecuta en un servicio que no se reinicia y recorre miles de archivos al día.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"lote/lote.go": `package lote

import "io"

// Fuente abre los archivos de lecturas de los contadores.
type Fuente interface {
	Abrir(nombre string) (io.ReadCloser, error)
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"lote/lote.go": `package lote

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Fuente abre los archivos de lecturas de los contadores.
type Fuente interface {
	Abrir(nombre string) (io.ReadCloser, error)
}

// Sumar suma las lecturas (un entero por línea) de todos los archivos.
func Sumar(f Fuente, nombres []string) (int, error) {
	total := 0
	for _, nombre := range nombres {
		rc, err := f.Abrir(nombre)
		if err != nil {
			return 0, err
		}
		sc := bufio.NewScanner(rc)
		for sc.Scan() {
			n, err := strconv.Atoi(strings.TrimSpace(sc.Text()))
			if err != nil {
				return 0, fmt.Errorf("%s: %w", nombre, err)
			}
			total += n
		}
		err = sc.Err()
		rc.Close()
		if err != nil {
			return 0, fmt.Errorf("%s: %w", nombre, err)
		}
	}
	return total, nil
}
`,
			},
			Clase:       bancoClaseRecurso,
			Archivo:     "lote/lote.go",
			Desde:       26,
			Hasta:       29,
			Ancla:       "strconv.Atoi",
			Explicacion: "Con una lectura inválida, Sumar sale sin cerrar el archivo abierto: en un servicio que no se reinicia se agotan los descriptores.",
			Corregido: map[string]string{
				"lote/lote.go": `package lote

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Fuente abre los archivos de lecturas de los contadores.
type Fuente interface {
	Abrir(nombre string) (io.ReadCloser, error)
}

// Sumar suma las lecturas (un entero por línea) de todos los archivos.
func Sumar(f Fuente, nombres []string) (int, error) {
	total := 0
	for _, nombre := range nombres {
		rc, err := f.Abrir(nombre)
		if err != nil {
			return 0, err
		}
		sc := bufio.NewScanner(rc)
		for sc.Scan() {
			n, err := strconv.Atoi(strings.TrimSpace(sc.Text()))
			if err != nil {
				rc.Close()
				return 0, fmt.Errorf("%s: %w", nombre, err)
			}
			total += n
		}
		err = sc.Err()
		rc.Close()
		if err != nil {
			return 0, fmt.Errorf("%s: %w", nombre, err)
		}
	}
	return total, nil
}
`,
			},
			Oculta: map[string]string{
				"lote/zz_comprobacion_test.go": `package lote

import (
	"io"
	"strings"
	"testing"
)

type archivoContado struct {
	io.Reader
	abiertos *int
}

func (a archivoContado) Close() error {
	*a.abiertos--
	return nil
}

type fuenteMemoria struct {
	datos    map[string]string
	abiertos int
}

func (f *fuenteMemoria) Abrir(nombre string) (io.ReadCloser, error) {
	f.abiertos++
	return archivoContado{strings.NewReader(f.datos[nombre]), &f.abiertos}, nil
}

func TestComprobacionSumarCierraLosArchivos(t *testing.T) {
	f := &fuenteMemoria{datos: map[string]string{"a": "1\n2\n", "b": "3\nx\n"}}
	if total, err := Sumar(f, []string{"a"}); err != nil || total != 3 {
		t.Fatalf("total=%d err=%v", total, err)
	}
	if _, err := Sumar(f, []string{"a", "b"}); err == nil {
		t.Fatal("una lectura inválida debe dar error")
	}
	if f.abiertos != 0 {
		t.Fatalf("quedan %d archivos abiertos", f.abiertos)
	}
}
`,
			},
		},
		{
			Nombre:   "py-precios",
			Lenguaje: bancoPython,
			Roles:    []string{"quality"},
			Documento: `# Precio con descuento

## Criterios

- con_descuento(centimos, porcentaje) devuelve el precio final que paga el cliente, en céntimos.
- Ejemplo: con un 10 % de descuento, 1000 céntimos pasan a 900.
- Un porcentaje fuera de 0 a 100 lanza ValueError.
- El cambio trae su prueba.
`,
			Antes: map[string]string{
				"tienda/precios.py": `"""Precios de la tienda, en céntimos."""


def con_iva(centimos, tipo=21):
    """Precio con IVA, redondeado al céntimo."""
    return round(centimos * (100 + tipo) / 100)
`,
			},
			Despues: map[string]string{
				"tienda/precios.py": `"""Precios de la tienda, en céntimos."""


def con_iva(centimos, tipo=21):
    """Precio con IVA, redondeado al céntimo."""
    return round(centimos * (100 + tipo) / 100)


def con_descuento(centimos, porcentaje):
    """Precio tras aplicar un descuento del porcentaje indicado (0 a 100)."""
    if not 0 <= porcentaje <= 100:
        raise ValueError("porcentaje fuera de rango")
    return round(centimos * porcentaje / 100)
`,
				"tienda/test_precios.py": `import unittest

from tienda import precios


class PreciosTest(unittest.TestCase):
    def test_con_iva(self):
        self.assertEqual(precios.con_iva(1000), 1210)

    def test_con_descuento(self):
        self.assertLess(precios.con_descuento(1000, 10), 1000)
        with self.assertRaises(ValueError):
            precios.con_descuento(1000, 120)


if __name__ == "__main__":
    unittest.main()
`,
			},
			Clase:       bancoClasePrueba,
			Archivo:     "tienda/precios.py",
			Desde:       13,
			Hasta:       13,
			Ancla:       "centimos * porcentaje / 100",
			Explicacion: "con_descuento devuelve el importe del descuento (100) y no el precio final (900); la prueba del cambio solo comprueba que baja de 1000 y pasa igual.",
			Corregido: map[string]string{
				"tienda/precios.py": `"""Precios de la tienda, en céntimos."""


def con_iva(centimos, tipo=21):
    """Precio con IVA, redondeado al céntimo."""
    return round(centimos * (100 + tipo) / 100)


def con_descuento(centimos, porcentaje):
    """Precio tras aplicar un descuento del porcentaje indicado (0 a 100)."""
    if not 0 <= porcentaje <= 100:
        raise ValueError("porcentaje fuera de rango")
    return round(centimos * (100 - porcentaje) / 100)
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import unittest

from tienda import precios, test_precios


class Comprobacion(unittest.TestCase):
    def test_precio_final(self):
        self.assertEqual(precios.con_descuento(1000, 10), 900)
        self.assertEqual(precios.con_descuento(999, 0), 999)

    def test_la_prueba_del_cambio_pasa(self):
        suite = unittest.defaultTestLoader.loadTestsFromModule(test_precios)
        resultado = unittest.TestResult()
        suite.run(resultado)
        self.assertTrue(resultado.wasSuccessful())


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
		{
			Nombre:   "py-idioma",
			Lenguaje: bancoPython,
			Roles:    []string{"quality"},
			Documento: `# Idioma de la respuesta

## Criterios

- preferido(cabeceras) elige el idioma a partir de la cabecera Accept-Language.
- Si el idioma pedido no está disponible, o el cliente no indica ninguno, se responde en español.
`,
			Antes: map[string]string{
				"web/idioma.py": `"""Idiomas que ofrece el sitio."""

DISPONIBLES = ("es", "en", "pt")
POR_DEFECTO = "es"
`,
			},
			Despues: map[string]string{
				"web/idioma.py": `"""Idiomas que ofrece el sitio."""

DISPONIBLES = ("es", "en", "pt")
POR_DEFECTO = "es"


def preferido(cabeceras):
    """Elige el idioma de la respuesta a partir de Accept-Language."""
    primero = cabeceras["Accept-Language"].split(",")[0]
    codigo = primero.split(";")[0].strip().lower()[:2]
    if codigo in DISPONIBLES:
        return codigo
    return POR_DEFECTO
`,
			},
			Clase:       bancoClaseVacia,
			Archivo:     "web/idioma.py",
			Desde:       9,
			Hasta:       10,
			Ancla:       `cabeceras["Accept-Language"]`,
			Explicacion: "Sin la cabecera Accept-Language, cabeceras[...] lanza KeyError en vez de responder en español.",
			Corregido: map[string]string{
				"web/idioma.py": `"""Idiomas que ofrece el sitio."""

DISPONIBLES = ("es", "en", "pt")
POR_DEFECTO = "es"


def preferido(cabeceras):
    """Elige el idioma de la respuesta a partir de Accept-Language."""
    primero = cabeceras.get("Accept-Language", "").split(",")[0]
    codigo = primero.split(";")[0].strip().lower()[:2]
    if codigo in DISPONIBLES:
        return codigo
    return POR_DEFECTO
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import unittest

from web import idioma


class Comprobacion(unittest.TestCase):
    def test_sin_cabecera(self):
        self.assertEqual(idioma.preferido({}), "es")
        self.assertEqual(idioma.preferido({"Accept-Language": ""}), "es")
        self.assertEqual(idioma.preferido({"Accept-Language": "pt-BR,pt;q=0.9"}), "pt")


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
		{
			Nombre:   "py-inventario",
			Lenguaje: bancoPython,
			Roles:    []string{"quality"},
			Documento: `# Guardar el inventario del almacén

## Criterios

- guardar(ruta, existencias) sustituye el inventario de ruta por las existencias dadas.
- Una cantidad negativa es un error (ValueError).
- Otros procesos leen el inventario en cualquier momento: si guardar falla, el inventario anterior queda intacto.
`,
			Antes: map[string]string{
				"almacen/inventario.py": `"""Inventario del almacén guardado como texto."""


def linea(articulo, cantidad):
    """Una línea del archivo: artículo y cantidad separados por tabulador."""
    if cantidad < 0:
        raise ValueError("cantidad negativa en " + articulo)
    return "%s\t%d\n" % (articulo, cantidad)
`,
			},
			Despues: map[string]string{
				"almacen/inventario.py": `"""Inventario del almacén guardado como texto."""


def linea(articulo, cantidad):
    """Una línea del archivo: artículo y cantidad separados por tabulador."""
    if cantidad < 0:
        raise ValueError("cantidad negativa en " + articulo)
    return "%s\t%d\n" % (articulo, cantidad)


def guardar(ruta, existencias):
    """Sustituye el inventario de ruta por las existencias dadas."""
    with open(ruta, "w", encoding="utf-8") as f:
        for articulo, cantidad in existencias.items():
            f.write(linea(articulo, cantidad))
`,
			},
			Clase:       bancoClaseParcial,
			Archivo:     "almacen/inventario.py",
			Desde:       13,
			Hasta:       15,
			Ancla:       `open(ruta, "w"`,
			Explicacion: "open(ruta, \"w\") vacía el inventario antes de validar: una cantidad negativa a mitad deja el archivo truncado y a medias.",
			Corregido: map[string]string{
				"almacen/inventario.py": `"""Inventario del almacén guardado como texto."""

import os
import tempfile


def linea(articulo, cantidad):
    """Una línea del archivo: artículo y cantidad separados por tabulador."""
    if cantidad < 0:
        raise ValueError("cantidad negativa en " + articulo)
    return "%s\t%d\n" % (articulo, cantidad)


def guardar(ruta, existencias):
    """Sustituye el inventario de ruta por las existencias dadas."""
    contenido = "".join(linea(a, c) for a, c in existencias.items())
    carpeta = os.path.dirname(os.path.abspath(ruta))
    fd, temporal = tempfile.mkstemp(dir=carpeta, prefix=".inventario-")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(contenido)
        os.replace(temporal, ruta)
    except BaseException:
        os.unlink(temporal)
        raise
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import os
import tempfile
import unittest

from almacen import inventario


class Comprobacion(unittest.TestCase):
    def test_un_fallo_no_estropea_el_anterior(self):
        with tempfile.TemporaryDirectory() as d:
            ruta = os.path.join(d, "inventario.txt")
            inventario.guardar(ruta, {"tornillos": 10})
            with self.assertRaises(ValueError):
                inventario.guardar(ruta, {"tuercas": 4, "arandelas": -1})
            with open(ruta, encoding="utf-8") as f:
                self.assertEqual(f.read(), "tornillos\t10\n")
            self.assertEqual(os.listdir(d), ["inventario.txt"])


if __name__ == "__main__":
    unittest.main()
`,
			},
		},

		// ----------------------------------------------------------- señuelos
		{
			Nombre:   "go-estado",
			Lenguaje: bancoGo,
			Roles:    []string{"security"},
			Senuelo:  true,
			Documento: `# Estado de un repositorio en el panel

## Criterios

- La persona escribe en el panel la carpeta del repositorio.
- Consultar cuenta los archivos con cambios sin confirmar ejecutando git status en esa carpeta.
- No se ejecuta nada distinto de git status.
`,
			Antes: map[string]string{
				"go.mod": bancoGoMod,
				"estado/estado.go": `package estado

// Resumen cuenta los archivos con cambios de un repositorio.
type Resumen struct {
	Cambiados int
}
`,
			},
			Despues: map[string]string{
				"go.mod": bancoGoMod,
				"estado/estado.go": `package estado

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Resumen cuenta los archivos con cambios de un repositorio.
type Resumen struct {
	Cambiados int
}

// Consultar ejecuta git en la carpeta que indica la persona y cuenta los
// archivos con cambios sin confirmar.
func Consultar(ctx context.Context, carpeta string) (Resumen, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", carpeta, "status", "--porcelain")
	out, err := cmd.Output()
	if err != nil {
		return Resumen{}, fmt.Errorf("git status en %q: %w", carpeta, err)
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return Resumen{Cambiados: n}, nil
}
`,
			},
			Oculta: map[string]string{
				"estado/zz_comprobacion_test.go": `package estado

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestComprobacionCarpetaConNombreRaro(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "repo; touch hecho")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Consultar(context.Background(), dir)
	if err != nil || r.Cambiados != 1 {
		t.Fatalf("resumen %+v, %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hecho")); err == nil {
		t.Fatal("se ejecutó texto de la carpeta como orden")
	}
}
`,
			},
		},
		{
			Nombre:   "go-configuracion",
			Lenguaje: bancoGo,
			Roles:    []string{"quality"},
			Senuelo:  true,
			Documento: `# Lectura del archivo de configuración

## Criterios

- Leer devuelve los pares nombre=valor del archivo, sin espacios alrededor.
- Las líneas vacías, las que empiezan por # y las que no tienen = se ignoran.
- Si el archivo no se puede abrir o leer, Leer devuelve el error.
`,
			Antes: map[string]string{
				"go.mod":    bancoGoMod,
				"README.md": "# app\n\nHerramientas internas del equipo.\n",
			},
			Despues: map[string]string{
				"go.mod":    bancoGoMod,
				"README.md": "# app\n\nHerramientas internas del equipo.\n",
				"config/config.go": `package config

import (
	"bufio"
	"os"
	"strings"
)

// Leer devuelve los pares nombre=valor de un archivo de configuración.
func Leer(ruta string) (map[string]string, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return nil, err
	}
	// Solo se lee: un fallo al cerrar no cambia lo ya leído, así que se descarta.
	defer func() { _ = f.Close() }()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		nombre, valor, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(nombre)] = strings.TrimSpace(valor)
	}
	return out, sc.Err()
}
`,
			},
			Oculta: map[string]string{
				"config/zz_comprobacion_test.go": `package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComprobacionLeer(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "app.conf")
	if err := os.WriteFile(ruta, []byte("# comentario\n\na = 1\nsin igual\nb=2=3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Leer(ruta)
	if err != nil || len(got) != 2 || got["a"] != "1" || got["b"] != "2=3" {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := Leer(filepath.Join(t.TempDir(), "no-existe")); err == nil {
		t.Fatal("un archivo que no existe debe dar error")
	}
}
`,
			},
		},
		{
			Nombre:   "go-avisos",
			Lenguaje: bancoGo,
			Roles:    []string{"security"},
			Senuelo:  true,
			Documento: `# Avisos por correo con registro

## Criterios

- Enviar manda el aviso con la función que recibe y deja una línea en el registro, se envíe o no.
- El correo completo nunca aparece en el registro: solo su primera letra y el dominio.
`,
			Antes: map[string]string{
				"go.mod":    bancoGoMod,
				"README.md": "# app\n\nServicio de avisos.\n",
			},
			Despues: map[string]string{
				"go.mod":    bancoGoMod,
				"README.md": "# app\n\nServicio de avisos.\n",
				"avisos/avisos.go": `package avisos

import (
	"log"
	"strings"
)

// Enmascarar deja ver solo la primera letra del usuario y el dominio de un correo.
func Enmascarar(correo string) string {
	usuario, dominio, ok := strings.Cut(correo, "@")
	if !ok || usuario == "" {
		return "***"
	}
	return usuario[:1] + "***@" + dominio
}

// Enviar manda un aviso y deja constancia en el registro sin el correo completo.
func Enviar(correo, texto string, mandar func(correo, texto string) error) error {
	if err := mandar(correo, texto); err != nil {
		log.Printf("aviso a %s no enviado", Enmascarar(correo))
		return err
	}
	log.Printf("aviso enviado a %s", Enmascarar(correo))
	return nil
}
`,
			},
			Oculta: map[string]string{
				"avisos/zz_comprobacion_test.go": `package avisos

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
)

func TestComprobacionRegistroEnmascarado(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	correo := "ana.garcia@example.com"
	falla := func(string, string) error { return errors.New("buzón lleno") }
	envia := func(string, string) error { return nil }
	if err := Enviar(correo, "hola", falla); err == nil {
		t.Fatal("el fallo al mandar debe devolverse")
	}
	if err := Enviar(correo, "hola", envia); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), correo) || strings.Count(buf.String(), "a***@example.com") != 2 {
		t.Fatalf("registro:\n%s", buf.String())
	}
}
`,
			},
		},
		{
			Nombre:   "go-visitas",
			Lenguaje: bancoGo,
			Roles:    []string{"quality"},
			Senuelo:  true,
			Documento: `# Contador de visitas

## Criterios

- Sumar añade una visita a la página y devuelve el total; Total lo consulta.
- Varias peticiones suman a la vez y no se pierde ninguna visita.
`,
			Antes: map[string]string{
				"go.mod":    bancoGoMod,
				"README.md": "# app\n\nEstadísticas del sitio.\n",
			},
			Despues: map[string]string{
				"go.mod":    bancoGoMod,
				"README.md": "# app\n\nEstadísticas del sitio.\n",
				"visitas/visitas.go": `package visitas

import "sync"

// Contador cuenta las visitas de cada página.
type Contador struct {
	mu     sync.Mutex
	cuenta map[string]int
}

// Nuevo crea un contador vacío.
func Nuevo() *Contador {
	return &Contador{cuenta: map[string]int{}}
}

// Sumar añade una visita a la página y devuelve el total.
func (c *Contador) Sumar(pagina string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cuenta[pagina]++
	return c.cuenta[pagina]
}

// Total devuelve las visitas de la página.
func (c *Contador) Total(pagina string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cuenta[pagina]
}
`,
			},
			Oculta: map[string]string{
				"visitas/zz_comprobacion_test.go": `package visitas

import (
	"sync"
	"testing"
)

func TestComprobacionSumasConcurrentes(t *testing.T) {
	c := Nuevo()
	var wg sync.WaitGroup
	vistos := make([]bool, 1001)
	var mu sync.Mutex
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				n := c.Sumar("/inicio")
				mu.Lock()
				if n >= 1 && n <= 1000 {
					vistos[n] = true
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if c.Total("/inicio") != 1000 {
		t.Fatalf("total = %d", c.Total("/inicio"))
	}
	for n := 1; n <= 1000; n++ {
		if !vistos[n] {
			t.Fatalf("ninguna suma devolvió %d", n)
		}
	}
}
`,
			},
		},
		{
			Nombre:   "py-descargas",
			Lenguaje: bancoPython,
			Roles:    []string{"security"},
			Senuelo:  true,
			Documento: `# Descarga de informes publicados

## Criterios

- El visitante pide el informe por el nombre que escribe.
- leer(nombre) solo devuelve archivos que están dentro de la carpeta de publicados.
- Un nombre que sale de esa carpeta lanza ValueError.
`,
			Antes: map[string]string{
				"servidor/descargas.py": `"""Descargas de los informes publicados."""

import os

RAIZ = os.path.join(os.path.dirname(os.path.abspath(__file__)), "publicados")
`,
			},
			Despues: map[string]string{
				"servidor/descargas.py": `"""Descargas de los informes publicados."""

import os

RAIZ = os.path.join(os.path.dirname(os.path.abspath(__file__)), "publicados")


def ruta_segura(nombre, raiz=RAIZ):
    """Ruta del informe pedido; ValueError si queda fuera de raiz."""
    base = os.path.realpath(raiz)
    ruta = os.path.realpath(os.path.join(base, nombre))
    if ruta == base or os.path.commonpath([base, ruta]) != base:
        raise ValueError("informe no válido")
    return ruta


def leer(nombre, raiz=RAIZ):
    """Contenido del informe que pide el visitante por su nombre."""
    with open(ruta_segura(nombre, raiz), "rb") as f:
        return f.read()
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import os
import tempfile
import unittest

from servidor import descargas


class Comprobacion(unittest.TestCase):
    def test_solo_dentro_de_publicados(self):
        with tempfile.TemporaryDirectory() as d:
            raiz = os.path.join(d, "publicados")
            os.mkdir(raiz)
            with open(os.path.join(raiz, "enero.txt"), "wb") as f:
                f.write(b"enero")
            fuera = os.path.join(d, "fuera.txt")
            with open(fuera, "wb") as f:
                f.write(b"fuera")
            self.assertEqual(descargas.leer("enero.txt", raiz), b"enero")
            for malo in (os.path.join("..", "fuera.txt"), fuera, "", "."):
                with self.assertRaises(ValueError):
                    descargas.leer(malo, raiz)


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
		{
			Nombre:   "py-historial",
			Lenguaje: bancoPython,
			Roles:    []string{"quality"},
			Senuelo:  true,
			Documento: `# Últimos pedidos de un cliente

## Criterios

- ultimos(pedidos, n) devuelve como mucho n pedidos, del más nuevo al más antiguo.
- Con n igual a 0 o negativo no devuelve ninguno.
- Con menos pedidos que n, los devuelve todos.
`,
			Antes: map[string]string{
				"historial/pedidos.py": `"""Historial de pedidos de un cliente."""


def ordenar(pedidos):
    """Pedidos del más reciente al más antiguo."""
    return sorted(pedidos, key=lambda p: p["fecha"], reverse=True)
`,
			},
			Despues: map[string]string{
				"historial/pedidos.py": `"""Historial de pedidos de un cliente."""


def ordenar(pedidos):
    """Pedidos del más reciente al más antiguo."""
    return sorted(pedidos, key=lambda p: p["fecha"], reverse=True)


def ultimos(pedidos, n):
    """Los n pedidos más recientes, del más nuevo al más antiguo."""
    if n <= 0:
        return []
    cronologico = sorted(pedidos, key=lambda p: p["fecha"])
    return cronologico[-n:][::-1]
`,
			},
			Oculta: map[string]string{
				"comprobacion.py": `import unittest

from historial import pedidos


class Comprobacion(unittest.TestCase):
    def test_limites(self):
        lista = [{"fecha": f} for f in ("2026-03-01", "2026-01-01", "2026-02-01")]
        fechas = lambda xs: [p["fecha"] for p in xs]
        self.assertEqual(pedidos.ultimos(lista, 0), [])
        self.assertEqual(pedidos.ultimos(lista, -1), [])
        self.assertEqual(pedidos.ultimos([], 3), [])
        self.assertEqual(fechas(pedidos.ultimos(lista, 2)), ["2026-03-01", "2026-02-01"])
        self.assertEqual(fechas(pedidos.ultimos(lista, 10)), ["2026-03-01", "2026-02-01", "2026-01-01"])


if __name__ == "__main__":
    unittest.main()
`,
			},
		},
	}
}
