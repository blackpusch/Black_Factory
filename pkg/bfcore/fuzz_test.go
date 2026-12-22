package bfcore

import (
	"slices"
	"strings"
	"testing"
)

// Semillas comunes a los fuzzers G4: casos que ya rompieron bf o rozan las reglas.
var g4Seeds = []string{
	"",
	"texto sin nada sensible",
	"ver $HOME/Documents/projects/x",
	"/Users/alice/proyecto y /home/bob/otro",
	"/Users/alice:/home/bob",
	"C:\\Users\\Alice\\repo y D:/Users/Bob",
	"correo dev@example.com, otro a.b+c@sub.example.org",
	"Authorization: Bearer abcdefgh12345678",
	"-----BEGIN RSA PRIVATE KEY-----",
	"postgres://user:pass@db:5432/x",
	"Server=x;Password=secreto;",
	"api_key = \"abcdef123456\"",
	"ghp_0123456789abcdefABCDEF",
	"eyJabcdefg.eyJhijklmn.opqrstuvw",
	"linea1\r\nlinea2\rlinea3\n",
	"\xef\xbb\xbf/Users/x/",
	strings.Repeat("Pwd=;", 16) + "Pwd" + "=" + "000", // Regresión d199b8558fd60f27
}

// RedactAllG4 sanitiza metadatos forenses: su salida no debe disparar ninguna regla G4.
func FuzzRedactAllG4(f *testing.F) {
	for _, s := range g4Seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := RedactAllG4(in)
		if got := ScanG4All(out); len(got) > 0 {
			t.Fatalf("RedactAllG4 deja coincidencias G4 %v\nentrada: %q\nsalida:  %q", rules(got), in, out)
		}
		if again := RedactAllG4(out); again != out {
			t.Fatalf("RedactAllG4 no es idempotente\nentrada: %q\n1ª: %q\n2ª: %q", in, out, again)
		}
	})
}

// RedactTier2Text promete dejar el texto «100% redactado» para las reglas Tier 2.
func FuzzRedactTier2Text(f *testing.F) {
	for _, s := range g4Seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out, reds := RedactTier2Text("f", in)
		for _, r := range g4Rules {
			if r.Tier == Tier2Environmental && r.Re.MatchString(out) {
				t.Fatalf("regla Tier 2 %s sigue coincidiendo\nentrada: %q\nsalida:  %q", r.Name, in, out)
			}
		}
		if len(reds) == 0 && out != in {
			t.Fatalf("sin redacciones pero el texto cambió\nentrada: %q\nsalida:  %q", in, out)
		}
		for _, r := range reds {
			if r.Count <= 0 || r.Field != "f" {
				t.Fatalf("redacción inválida %+v para %q", r, in)
			}
		}
	})
}

// ScanTier1: números de línea válidos y modo no estricto ⊆ modo estricto.
func FuzzScanTier1(f *testing.F) {
	for _, s := range g4Seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		nLines := len(strings.Split(normalizeLineEndings(in), "\n"))
		strict := ScanTier1("", in, true)
		loose := ScanTier1("", in, false)
		for _, g := range strict {
			if g.Line < 1 || g.Line > nLines {
				t.Fatalf("línea %d fuera de rango [1,%d] en %q", g.Line, nLines, in)
			}
		}
		for _, g := range loose {
			if g.Tier != Tier1HardSecret {
				t.Fatalf("modo no estricto devolvió Tier %d (%s)", g.Tier, g.Rule)
			}
			if !slices.Contains(strict, g) {
				t.Fatalf("hallazgo no estricto %+v ausente en modo estricto", g)
			}
		}
	})
}

// EvaluateFTDBounds: contabilidad coherente e independiente del orden de las rutas.
func FuzzEvaluateFTDBounds(f *testing.F) {
	f.Add("a/x.go\na/x_test.go", 0)
	f.Add("a/x_test.go\nb/y.go", 5)
	f.Add("./A/x.go\na\\x.go\n  \n", 1)
	f.Add("a/1.go\na/1_test.go\na/2_test.go\na/3_test.go\na/4_test.go\na/5_test.go\na/6_test.go", 3)
	f.Add("x.go\n../y.go\n/abs/z.go", -2)
	f.Fuzz(func(t *testing.T, list string, max int) {
		paths := strings.Split(list, "\n")
		ev := EvaluateFTDBounds(paths, max)
		if ev.PhysicalCount != ev.EffectiveCount+ev.ExemptTestCount {
			t.Fatalf("physical %d != effective %d + exempt %d para %q", ev.PhysicalCount, ev.EffectiveCount, ev.ExemptTestCount, paths)
		}
		if ev.ExemptTestCount > MaxFTDExemptGoTests {
			t.Fatalf("exentos %d > %d", ev.ExemptTestCount, MaxFTDExemptGoTests)
		}
		if ev.WithinBounds && (ev.PhysicalCount == 0 || ev.PhysicalCount > MaxFTDPhysicalFiles || len(ev.RootModules) > MaxFTDRootModules) {
			t.Fatalf("WithinBounds con límites violados: %+v", ev)
		}
		rev := slices.Clone(paths)
		slices.Reverse(rev)
		ev2 := EvaluateFTDBounds(rev, max)
		if ev.PhysicalCount != ev2.PhysicalCount || ev.EffectiveCount != ev2.EffectiveCount ||
			ev.ExemptTestCount != ev2.ExemptTestCount || ev.WithinBounds != ev2.WithinBounds ||
			len(ev.RootModules) != len(ev2.RootModules) {
			t.Fatalf("depende del orden:\n%q → %+v\n%q → %+v", paths, ev, rev, ev2)
		}
	})
}

func rules(fs []G4Finding) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Rule
	}
	return out
}
