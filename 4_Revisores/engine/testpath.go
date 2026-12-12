package reviewers

import (
	"regexp"
	"strings"
)

// reTestJS reconoce los nombres de prueba de JavaScript y TypeScript:
// <nombre>.test.<ext> y <nombre>.spec.<ext>.
var reTestJS = regexp.MustCompile(`\.(test|spec)\.(js|jsx|ts|tsx|mjs|cjs)$`)

// testDirs son los nombres de carpeta que marcan su contenido como prueba.
var testDirs = map[string]bool{
	"testdata": true, "fixtures": true, "fixture": true,
	"tests": true, "test": true, "__tests__": true,
}

// IsTestPath dice si la ruta p (con / como separador) es de una prueba: el
// archivo termina en _test.go, _test.py, .test.<ext> o .spec.<ext> (ext js,
// jsx, ts, tsx, mjs, cjs); su nombre empieza por test_ y termina en .py; o
// alguna carpeta de la ruta se llama testdata, fixtures, fixture, tests, test
// o __tests__. Nada más cuenta como prueba.
func IsTestPath(p string) bool {
	segs := strings.Split(p, "/")
	base := segs[len(segs)-1]
	switch {
	case strings.HasSuffix(base, "_test.go"), strings.HasSuffix(base, "_test.py"):
		return true
	case reTestJS.MatchString(base):
		return true
	case strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py"):
		return true
	}
	for _, d := range segs[:len(segs)-1] {
		if testDirs[d] {
			return true
		}
	}
	return false
}
