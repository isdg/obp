package node

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/virtual-kubelet/virtual-kubelet/node/nodeutil"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

type pki struct {
	caFile string
	ca     *x509.Certificate
	caKey  *ecdsa.PrivateKey
}

func newPKI(t *testing.T) pki {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(der)
	f := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(f, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return pki{caFile: f, ca: ca, caKey: key}
}

func (p pki) client(t *testing.T, cn string, groups ...string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: cn, Organization: groups},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// serve runs the node's auth in front of a handler that always answers 200. The API
// server's SubjectAccessReview endpoint is played over HTTP and allows only `allowed`.
func serve(t *testing.T, p pki, allowed string) *httptest.Server {
	t.Helper()
	apiserver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/apis/authorization.k8s.io/v1/subjectaccessreviews" {
			http.NotFound(w, r)
			return
		}
		var sar authzv1.SubjectAccessReview
		if err := json.NewDecoder(r.Body).Decode(&sar); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		want := authzv1.ResourceAttributes{Verb: "get", Version: "v1", Resource: "nodes", Subresource: "proxy", Name: "tmux-test"}
		sar.Status.Allowed = sar.Spec.User == allowed && sar.Spec.ResourceAttributes != nil && *sar.Spec.ResourceAttributes == want
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sar)
	}))
	t.Cleanup(apiserver.Close)
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: apiserver.URL})
	if err != nil {
		t.Fatal(err)
	}
	auth, err := webhookAuth(cs, Config{NodeName: "tmux-test", ClientCAFile: p.caFile})
	if err != nil {
		t.Fatal(err)
	}
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	serving, err := selfSigned("tmux-test", "127.0.0.1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nodeutil.WithAuth(auth, ok))
	srv.TLS = serverTLS(serving)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, srv *httptest.Server, cert *tls.Certificate) int {
	t.Helper()
	cfg := &tls.Config{InsecureSkipVerify: true} //nolint:gosec // test server cert
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	res, err := c.Get(srv.URL + "/containerLogs/demo/worker/agent")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestNodeAPIRejectsAnonymousCallers(t *testing.T) {
	p := newPKI(t)
	if code := get(t, serve(t, p, "kube-apiserver"), nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous request: got %d, want 401", code)
	}
}

func TestNodeAPIRejectsCertificatesFromAnotherCA(t *testing.T) {
	p, other := newPKI(t), newPKI(t)
	cert := other.client(t, "kube-apiserver")
	if code := get(t, serve(t, p, "kube-apiserver"), &cert); code != http.StatusUnauthorized {
		t.Fatalf("foreign certificate: got %d, want 401", code)
	}
}

func TestNodeAPIDefersToClusterAuthorization(t *testing.T) {
	p := newPKI(t)
	srv := serve(t, p, "kube-apiserver")
	apiserver := p.client(t, "kube-apiserver")
	if code := get(t, srv, &apiserver); code != http.StatusOK {
		t.Fatalf("authorized caller: got %d, want 200", code)
	}
	agent := p.client(t, "system:serviceaccount:demo:worker-a")
	if code := get(t, srv, &agent); code != http.StatusForbidden {
		t.Fatalf("caller the cluster denies: got %d, want 403", code)
	}
}
