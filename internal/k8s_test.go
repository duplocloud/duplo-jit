package internal

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/duplocloud/duplo-jit/duplocloud"
	clientauthv1beta1 "k8s.io/client-go/pkg/apis/clientauthentication/v1beta1"
)

// CacheGetHelpdeskK8sConfigOutput drops a credential with five minutes or less left.
func TestConvertHelpdeskK8sCreds_FallbackExpiryOutlivesCacheMargin(t *testing.T) {
	creds := ConvertHelpdeskK8sCreds(&duplocloud.HelpdeskK8sClusterConfig{ApiServer: "https://example.invalid", Token: "fake-token"})

	if left := time.Until(creds.Status.ExpirationTimestamp.Time); left <= 5*time.Minute {
		t.Errorf("expected the fallback expiry to outlive the cache's five-minute margin, got %v left", left)
	}
}

func helpdeskCredsFor(server string, caPEM []byte, insecureSkipTLSVerify bool) *clientauthv1beta1.ExecCredential {
	return &clientauthv1beta1.ExecCredential{
		Spec: clientauthv1beta1.ExecCredentialSpec{
			Cluster: &clientauthv1beta1.Cluster{
				Server:                   server,
				CertificateAuthorityData: caPEM,
				InsecureSkipTLSVerify:    insecureSkipTLSVerify,
			},
		},
		Status: &clientauthv1beta1.ExecCredentialStatus{Token: "fake-token"},
	}
}

func statusResponder(code int, reason string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"` + reason + `","code":` + strconv.Itoa(code) + `}`))
	}
}

// A body the ping decodes cleanly, so TLS verification is the only thing left that can fail it.
func serviceAccountListResponder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"kind":"ServiceAccountList","apiVersion":"v1","items":[]}`))
}

// A namespace-mode token only has RBAC in its own target namespace (almost never literally
// "default"), so this probe routinely 403s for a perfectly live token. A Kubernetes API server
// only returns Forbidden after authentication already succeeded, so that must not invalidate the
// cache — see the comment on PingHelpdeskK8sCreds.
func TestPingHelpdeskK8sCreds_ForbiddenIsTreatedAsLive(t *testing.T) {
	ts := httptest.NewServer(statusResponder(http.StatusForbidden, "Forbidden"))
	defer ts.Close()

	creds := helpdeskCredsFor(ts.URL, nil, true)

	if err := PingHelpdeskK8sCreds(creds); err != nil {
		t.Errorf("expected a 403 to be treated as a live token, got error: %v", err)
	}
}

// Unlike Forbidden, Unauthorized means authentication itself failed — the token is genuinely
// dead and the cache entry must still be invalidated.
func TestPingHelpdeskK8sCreds_UnauthorizedIsTreatedAsDead(t *testing.T) {
	ts := httptest.NewServer(statusResponder(http.StatusUnauthorized, "Unauthorized"))
	defer ts.Close()

	creds := helpdeskCredsFor(ts.URL, nil, true)

	if err := PingHelpdeskK8sCreds(creds); err == nil {
		t.Error("expected a 401 to be treated as a dead token, got nil error")
	}
}

// Proves the ping actually verifies the server's certificate against the credential's own CA
// data now, rather than always connecting with Insecure: true regardless of what the credential
// carries — succeeds here because the CA matches the server actually presenting it.
func TestPingHelpdeskK8sCreds_SucceedsWithMatchingClusterCAData(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(serviceAccountListResponder))
	defer ts.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	creds := helpdeskCredsFor(ts.URL, caPEM, false)

	if err := PingHelpdeskK8sCreds(creds); err != nil {
		t.Errorf("expected ping to succeed using the cluster's own CA data, got: %v", err)
	}
}

// The other half of the proof above: an unrelated CA must still fail TLS verification when
// InsecureSkipTLSVerify is false — if this passed, the ping would still be silently skipping
// verification exactly like the pre-fix Insecure: true did.
func TestPingHelpdeskK8sCreds_RejectsMismatchedCAWhenNotInsecure(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(serviceAccountListResponder))
	defer target.Close()

	// Every httptest TLS server presents the same built-in certificate, so the wrong CA has to be minted here.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "unrelated-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	wrongCAPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	creds := helpdeskCredsFor(target.URL, wrongCAPEM, false)

	if err := PingHelpdeskK8sCreds(creds); err == nil {
		t.Error("expected ping to fail TLS verification against an unrelated CA, got nil error")
	}
}
