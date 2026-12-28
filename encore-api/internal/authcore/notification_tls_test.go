package authcore

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVerificationEmailLoadsOperatorCAWithoutDisablingTLSVerification(t *testing.T) {
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generate fixture CA")
	}
	now := time.Now()
	caTemplate := &x509.Certificate{SerialNumber: big.NewInt(101), Subject: pkix.Name{CommonName: "notification fixture root"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal("create fixture CA")
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal("parse fixture CA")
	}
	serverKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("generate fixture TLS key")
	}
	serverTemplate := &x509.Certificate{SerialNumber: big.NewInt(102), Subject: pkix.Name{CommonName: "127.0.0.1"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, BasicConstraintsValid: true}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, ca, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatal("create fixture server certificate")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{serverDER, caDER}, PrivateKey: serverKey}}}
	server.StartTLS()
	defer server.Close()

	caPath := filepath.Join(t.TempDir(), "source-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0600); err != nil {
		t.Fatal("write fixture CA")
	}
	t.Setenv("NOTIFICATION_ENCORE_BASE_URL", server.URL)
	t.Setenv("NOTIFICATION_VERIFICATION_TOKEN", "verification-test-identity-at-least-32")
	t.Setenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID", "test")
	for _, path := range []string{caPath, ""} {
		t.Setenv("NOTIFICATION_ENCORE_CA_FILE", path)
		send, err := newVerificationSender()
		if err != nil {
			t.Fatal(err)
		}
		err = send(context.Background(), "person@example.org", "123456", true, time.Now().Add(time.Minute))
		if (err == nil) != (path == caPath) {
			t.Fatal("unexpected private CA verification result")
		}
	}
}

func TestVerificationEmailCAFileRejectsMalformedAndNonCAFiles(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string][]byte{"malformed": []byte("not a certificate"), "empty": nil} {
		path := filepath.Join(dir, name+".pem")
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal("write invalid fixture")
		}
		if _, err := loadNotificationRoots(path); err == nil {
			t.Fatalf("invalid CA file %q accepted", name)
		}
	}
	if _, err := loadNotificationRoots(filepath.Join(dir, "missing.pem")); err == nil {
		t.Fatal("missing CA file accepted")
	}
	if _, err := loadNotificationRoots("relative-ca.pem"); err == nil {
		t.Fatal("relative CA path accepted")
	}
}
