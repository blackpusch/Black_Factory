package bfcore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// BCSX-R18: Firma de la aprobación con la llave de la Mac

// ParseApproverKey interpreta una clave de approver_keys: base64 de una clave
// pública ECDSA P-256 en DER SubjectPublicKeyInfo.
func ParseApproverKey(s string) (*ecdsa.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("approver_keys: %q no es base64: %w", short(s), err)
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("approver_keys: %q no es una clave pública: %w", short(s), err)
	}
	ec, ok := pub.(*ecdsa.PublicKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, fmt.Errorf("approver_keys: %q no es una clave ECDSA P-256", short(s))
	}
	return ec, nil
}

// ApproverKeyID es la huella corta de una clave de approver_keys (16 hex del
// SHA-256 de su texto base64).
func ApproverKeyID(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16] + "…"
	}
	return s
}
