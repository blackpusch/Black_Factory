package bfcore

import (
	"strings"
	"testing"
)

func hasEmailFinding(fs []G4Finding) bool {
	for _, f := range fs {
		if f.Rule == "email_address" {
			return true
		}
	}
	return false
}

func TestG4EmailExampleDomainsExcluded(t *testing.T) {
	negatives := []string{
		"contacto: alice" + "@" + "example.invalid",
		"contacto: bob" + "@" + "sub.example.com",
		"contacto: carol" + "@" + "x.test",
		"dev" + "@" + "example.org y ops" + "@" + "example.net",
		"Dev" + "@" + "EXAMPLE.COM y qa" + "@" + "Mail.Example.Org",
		"x" + "@" + "a.b.INVALID",
	}
	for _, line := range negatives {
		if fs := ScanG4All(line); hasEmailFinding(fs) {
			t.Errorf("correo de dominio de ejemplo no debia marcar en %q: %+v", line, fs)
		}
	}

	positives := []string{
		"contacto: dave" + "@" + "corp.org",
		// El TLD .example sigue contando como correo sensible.
		"contacto: erin" + "@" + "acme.example",
		// Dominios que solo se parecen a los de ejemplo.
		"frank" + "@" + "example.com.au",
		"gina" + "@" + "myexample.com",
		"hank" + "@" + "x.testing.org",
		// Linea mixta: un correo de ejemplo y uno real marca.
		"alice" + "@" + "example.invalid y dave" + "@" + "corp.org",
		"dave" + "@" + "corp.org y alice" + "@" + "example.invalid",
	}
	for _, line := range positives {
		if fs := ScanG4All(line); !hasEmailFinding(fs) {
			t.Errorf("correo real debia marcar en %q: %+v", line, fs)
		}
	}
}

func TestG4EmailExampleDomainsStillRedacted(t *testing.T) {
	in := "alice" + "@" + "example.invalid"
	out, reds := RedactTier2Text("f", in)
	if out != "[REDACTED:G4:email_address]" || len(reds) != 1 || reds[0].Count != 1 {
		t.Fatalf("RedactTier2Text debe seguir redactando correos de ejemplo: %q %+v", out, reds)
	}
}

func TestG4ConnPasswordParamScanLines(t *testing.T) {
	const pwd = "Pwd" + "=" + "000"
	in := strings.Join([]string{
		"x" + pwd, // Sin delimitador.
		strings.Repeat("Pwd=;", 16) + pwd,
		"Pwd" + "=" + "00", // Valor demasiado corto.
	}, "\n")
	for name, findings := range map[string][]G4Finding{
		"ScanG4All": ScanG4All(in),
		"ScanTier1": ScanTier1("source", in, false),
	} {
		if len(findings) != 1 || findings[0].Rule != "conn_password_param" || findings[0].Line != 2 {
			t.Errorf("%s debe detectar solo conn_password_param en la línea 2, obtuvo %+v", name, findings)
		}
	}
}

func TestRedactAllG4ConnPasswordParamDelimiters(t *testing.T) {
	const marker = "[REDACTED:G4:conn_password_param]"
	const pwd = "Pwd" + "=" + "000"
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"crasher_d199b8558fd60f27", strings.Repeat("Pwd=;", 16) + pwd, strings.Repeat("Pwd=;", 16) + marker},
		{"25_repeticiones", strings.Repeat("Pwd=;", 25) + pwd, strings.Repeat("Pwd=;", 25) + marker},
		{
			"varios_parametros",
			"Server=db;" + pwd + ";Password" + "=" + "123" + ";Database=app",
			"Server=db;" + marker + ";" + marker + ";Database=app",
		},
		{"comilla_doble", `"` + pwd, `"` + marker},
		{"comilla_simple", "'" + pwd, "'" + marker},
		{"espacio", " " + pwd, " " + marker},
		{"tabulador", "\t" + pwd, "\t" + marker},
		{"inicio", pwd, marker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactAllG4(tc.in)
			if out != tc.want {
				t.Errorf("RedactAllG4 devolvio %q, se esperaba %q", out, tc.want)
			}
			if findings := ScanG4All(out); len(findings) != 0 {
				t.Errorf("RedactAllG4 dejo hallazgos G4: %+v", findings)
			}
			if again := RedactAllG4(out); again != out {
				t.Errorf("RedactAllG4 no es idempotente: %q -> %q", out, again)
			}
		})
	}
}
