package bfcore

import "testing"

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
