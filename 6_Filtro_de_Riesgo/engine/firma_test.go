package riskgate

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bfcore "blackfactory/pkg/bfcore"
)

// testKey crea una llave P-256 de software (el Secure Enclave no está en CI) y
// devuelve su clave pública en el formato de approver_keys y un firmante.
func testKey(t *testing.T) (string, Signer) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der), func(msg []byte) (string, error) {
		h := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, priv, h[:])
		return base64.StdEncoding.EncodeToString(sig), err
	}
}

// signedTask crea una tarea HITL cuyo commit base declara approver_keys.
func signedTask(t *testing.T, keys ...string) string {
	t.Helper()
	cfg, _ := json.Marshal(map[string]any{"approver_keys": keys})
	task, _ := pipeline(t, opts{initFiles: map[string]string{".blackfactory.json": string(cfg)},
		files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if _, err := Check(task, []string{"cambio sensible"}, now); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestApprovalSignatureRequired(t *testing.T) {
	t.Parallel()
	pub, sign := testKey(t)
	other, otherSign := testKey(t)
	task := signedTask(t, other, pub)

	if _, err := Approve(task, "Black", shown(t, task), now); err == nil || !strings.Contains(err.Error(), "llave de la Mac") {
		t.Fatalf("sin firmante no se aprueba: %v", err)
	}
	if _, err := os.Stat(filepath.Join(task, "gate", "approval.json")); !os.IsNotExist(err) {
		t.Fatal("un intento fallido no deja approval.json")
	}
	if _, err := ApproveSigned(task, "Black", shown(t, task), now, func([]byte) (string, error) {
		return "", errors.New("Touch ID cancelado")
	}); err == nil || !strings.Contains(err.Error(), "Touch ID cancelado") {
		t.Fatalf("firma cancelada: %v", err)
	}
	// Una llave que no está en approver_keys no vale.
	_, stranger := testKey(t)
	if _, err := ApproveSigned(task, "Black", shown(t, task), now, stranger); err == nil {
		t.Fatal("una llave ajena no firma")
	}
	a, err := ApproveSigned(task, "Black", shown(t, task), now, sign)
	if err != nil || a.Signature == "" || a.KeyID != bfcore.ApproverKeyID(pub) {
		t.Fatalf("firma válida: %+v %v", a, err)
	}
	if st, err := GetStatus(task); err != nil || !st.Cleared || st.SignatureError != "" {
		t.Fatalf("aprobada y firmada: %+v %v", st, err)
	}
	// La segunda llave declarada también sirve.
	if a, err := ApproveSigned(task, "Black", shown(t, task), now, otherSign); err != nil || a.KeyID != bfcore.ApproverKeyID(other) {
		t.Fatalf("segunda llave: %+v %v", a, err)
	}
}

// Escribir o retocar approval.json a mano no despeja la tarea si el
// repositorio exige firma.
func TestForgedApprovalRejected(t *testing.T) {
	t.Parallel()
	pub, sign := testKey(t)
	task := signedTask(t, pub)
	path := filepath.Join(task, "gate", "approval.json")
	r := shown(t, task)
	forged := Approval{By: "Black", ApprovedAt: now.Format("2006-01-02T15:04:05Z07:00"), Head: r.Head, Dirty: r.Dirty, Cycle: r.Cycle, Reasons: reasonsHash(r)}
	if err := writeJSON(path, forged); err != nil {
		t.Fatal(err)
	}
	if st, err := GetStatus(task); err != nil || st.Cleared || !strings.Contains(st.SignatureError, "no está firmada") {
		t.Fatalf("sin firma: %+v %v", st, err)
	}
	a, err := ApproveSigned(task, "Black", r, now, sign)
	if err != nil {
		t.Fatal(err)
	}
	// Cambiar quién aprueba invalida la firma.
	a.By = "Otro"
	writeJSON(path, a)
	if st, _ := GetStatus(task); st.Cleared || !strings.Contains(st.SignatureError, "no es válida") {
		t.Fatalf("firma de otro contenido: %+v", st)
	}
	// Una firma ilegible tampoco.
	a.By, a.Signature = "Black", "@@@"
	writeJSON(path, a)
	if st, _ := GetStatus(task); st.Cleared || st.SignatureError == "" {
		t.Fatalf("firma ilegible: %+v", st)
	}
}

// Sin approver_keys en el commit base, la aprobación sin firma sigue valiendo.
func TestApprovalWithoutKeysUnchanged(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if _, err := Check(task, []string{"cambio sensible"}, now); err != nil {
		t.Fatal(err)
	}
	called := false
	a, err := ApproveSigned(task, "Black", shown(t, task), now, func([]byte) (string, error) { called = true; return "", nil })
	if err != nil || called || a.Signature != "" {
		t.Fatalf("sin llaves no se firma: %+v %v llamado=%v", a, err, called)
	}
	if st, err := GetStatus(task); err != nil || !st.Cleared {
		t.Fatalf("aprobada: %+v %v", st, err)
	}
}

// El mensaje firmado lleva el formato que exige bf-llave y el estado que vio
// la persona.
func TestApprovalMessage(t *testing.T) {
	t.Parallel()
	a := Approval{By: "Black", ApprovedAt: "t", Head: "h", Dirty: "d", Cycle: 2, Reasons: "r"}
	var m map[string]any
	if err := json.Unmarshal(ApprovalMessage(a, Result{Branch: "bf/x", Base: "b"}), &m); err != nil {
		t.Fatal(err)
	}
	if m["formato"] != ApprovalFormat || m["branch"] != "bf/x" || m["head"] != "h" || m["base"] != "b" || m["by"] != "Black" || m["cycle"] != 2.0 {
		t.Fatalf("mensaje: %v", m)
	}
}
