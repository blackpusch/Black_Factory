package reviewers

import (
	"strings"
	"testing"

	bfcore "blackfactory/pkg/bfcore"
)

func TestPacketMDBastionPreexisting(t *testing.T) {
	t.Parallel()
	p := PacketInfo{BastionScanned: true, Bastion: []bfcore.BastionFinding{
		{Tool: "trivy", Rule: "CVE-1", File: "go.sum", Severity: "HIGH", Preexisting: true},
		{Tool: "trivy", Rule: "CVE-2", File: "go.sum", Severity: "HIGH", Grave: true},
		{Tool: "trivy", Rule: "CVE-3", File: "go.sum", Severity: "LOW"},
	}}
	md := packetMD(p, t.TempDir(), "")
	if !strings.Contains(md, "trivy CVE-1 (go.sum, HIGH) [preexistente]") || strings.Count(md, " [preexistente]") != 1 {
		t.Fatalf("solo CVE-1 debe llevar la marca de preexistente:\n%s", md)
	}
}
