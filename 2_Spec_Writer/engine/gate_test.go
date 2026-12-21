package specwriter

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	bfcore "blackfactory/pkg/bfcore"
)

func specKey(t *testing.T) (string, Signer) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der), func(msg []byte) (string, error) {
		hash := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
		return base64.StdEncoding.EncodeToString(sig), err
	}
}

func specRepo(t *testing.T, config string) string {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	if config != "" {
		if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", ".blackfactory.json")
	}
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "--allow-empty", "-qm", "base")
	return repo
}

func TestGateForRepoSignedApproval(t *testing.T) {
	pub, sign := specKey(t)
	other, _ := specKey(t)
	_, stranger := specKey(t)
	repo := specRepo(t, fmt.Sprintf(`{"approver_keys":[%q,%q]}`, other, pub))
	// El árbol de trabajo no puede quitar las llaves de HEAD.
	if err := os.Remove(filepath.Join(repo, ".blackfactory.json")); err != nil {
		t.Fatal(err)
	}
	t.Run("aprobación sin firma", func(t *testing.T) {
		_, path := readySpec(t)
		if err := Approve(path, "Ana", now); err != nil {
			t.Fatal(err)
		}
		if r, err := GateForRepo(path, false, repo); err != nil || r.OK || !hasIssue(r, "approval_sig") {
			t.Fatalf("se esperaba un fallo de firma: %+v, %v", r, err)
		}
	})

	_, path := readySpec(t)
	check := func(t *testing.T, wantOK bool) {
		t.Helper()
		r, err := GateForRepo(path, false, repo)
		if err != nil || r.OK != wantOK || !r.OK && len(r.Issues) == 0 {
			t.Fatalf("GateForRepo: esperado OK=%v, recibido %+v, %v", wantOK, r, err)
		}
	}
	if r, err := GateForRepo(path, true, repo); err != nil || !r.OK {
		t.Fatalf("el gate de contenido no exige firma: %+v, %v", r, err)
	}
	doc, err := bfcore.ParseFile(filepath.Dir(path), path)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"formato":"bf-spec-approval-v1","id":%q,"approval_hash":%q}`, doc.Meta.ID, BodyHash(doc.Body))
	if err := ApproveSigned(path, "Ana", now, repo, func(msg []byte) (string, error) {
		if string(msg) != want {
			t.Fatalf("mensaje firmado: %s, esperado %s", msg, want)
		}
		return sign(msg)
	}); err != nil {
		t.Fatal(err)
	}
	check(t, true)
	signed, err := bfcore.ParseFile(filepath.Dir(path), path)
	if err != nil {
		t.Fatal(err)
	}
	ex := signed.Meta.Extra
	if ex["approval_sig"] == "" || ex["approval_key_id"] != bfcore.ApproverKeyID(pub) {
		t.Fatalf("firma o llave incorrecta: %v", ex)
	}

	foreign, err := stranger([]byte(want))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, field, value string }{
		{"firma ajena", "approval_sig", foreign},
		{"firma ilegible", "approval_sig", "@@@"},
		{"sin identificador", "approval_key_id", `""`},
		{"otra llave autorizada", "approval_key_id", bfcore.ApproverKeyID(other)},
		{"otra spec", "id", "spec-otra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() {
				if err := os.WriteFile(path, []byte(signed.Raw), 0o644); err != nil {
					t.Fatal(err)
				}
			})
			setFM(t, path, map[string]string{tc.field: tc.value})
			check(t, false)
		})
	}
	replaceSection(t, path, "## Out of scope", "PDF.")
	check(t, false)
	// Incluso recalcular approval_hash a mano debe dejar la firma obsoleta.
	changed, err := bfcore.ParseFile(filepath.Dir(path), path)
	if err != nil {
		t.Fatal(err)
	}
	setFM(t, path, map[string]string{"approval_hash": BodyHash(changed.Body)})
	if r := mustGate(t, path, false); !r.OK {
		t.Fatalf("el hash recalculado debe superar el gate clásico: %+v", r)
	}
	check(t, false)
}

func TestApproveSignedFailureDoesNotWrite(t *testing.T) {
	pub, sign := specKey(t)
	_, stranger := specKey(t)
	repo := specRepo(t, fmt.Sprintf(`{"approver_keys":[%q]}`, pub))
	_, path := readySpec(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, signer := range map[string]Signer{
		"sin firmante": nil,
		"cancelación":  func([]byte) (string, error) { return "", errors.New("cancelado") },
		"otra llave":   stranger,
	} {
		t.Run(name, func(t *testing.T) {
			if err := ApproveSigned(path, "Ana", now, repo, signer); err == nil {
				t.Fatal("se aprobó sin firma válida")
			}
			if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
				t.Fatalf("se alteró el borrador: %v", err)
			}
		})
	}
	err = ApproveSigned(path, "Ana", now, repo, func(msg []byte) (string, error) {
		replaceSection(t, path, "## Out of scope", "PDF.")
		return sign(msg)
	})
	if err == nil {
		t.Fatal("se aprobó pese a un cambio durante la firma")
	}
	doc, err := bfcore.ParseFile(filepath.Dir(path), path)
	if err != nil || doc.Meta.Status != StatusDraft || !strings.Contains(doc.Body, "PDF.") {
		t.Fatalf("no se conservó la edición del borrador: %v", err)
	}
}

func TestGateForRepoWithoutKeys(t *testing.T) {
	_, path := readySpec(t)
	for _, repo := range []string{"", specRepo(t, ""), specRepo(t, "{}")} {
		if err := ApproveSigned(path, "Ana", now, repo, func([]byte) (string, error) {
			t.Fatal("sin llaves no debe llamar al firmante")
			return "", nil
		}); err != nil {
			t.Fatal(err)
		}
		want := mustGate(t, path, false)
		if got, err := GateForRepo(path, false, repo); err != nil || !want.OK || !reflect.DeepEqual(got, want) {
			t.Fatalf("sin llaves: %+v, %v, esperado %+v", got, err, want)
		}
	}
	repo := specRepo(t, `{"approver_keys":["inválida"]}`)
	if r, err := GateForRepo(path, false, repo); err == nil || r.OK {
		t.Fatalf("configuración inválida: %+v, %v", r, err)
	}
}
