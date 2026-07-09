package tlsutil

import (
	"crypto/x509"
	"testing"
	"time"
)

func TestSelfSignedCert(t *testing.T) {
	cert, err := SelfSignedCert()
	if err != nil {
		t.Fatalf("SelfSignedCert: %v", err)
	}
	if len(cert.Certificate) == 0 {
		t.Fatal("no DER blocks in certificate")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	if leaf.Subject.CommonName != "metrics-server-mock" {
		t.Errorf("CN = %q", leaf.Subject.CommonName)
	}
	if time.Now().After(leaf.NotAfter) {
		t.Error("certificate already expired")
	}
	hasServerAuth := false
	for _, u := range leaf.ExtKeyUsage {
		if u == x509.ExtKeyUsageServerAuth {
			hasServerAuth = true
		}
	}
	if !hasServerAuth {
		t.Error("missing ServerAuth ext key usage")
	}
	if cert.PrivateKey == nil {
		t.Error("missing private key")
	}
}
