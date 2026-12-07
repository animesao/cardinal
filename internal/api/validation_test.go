//go:build linux

package api

import (
	"bytes"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// useIsolatedDataDir points the runtime at a throwaway state directory so
// validation tests never touch real container or image state.
func useIsolatedDataDir(t *testing.T) {
	t.Helper()
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
}

// The reference "nginx" would require registry traffic. Each request below is
// invalid, so a correct handler must reject it with 400 before any pull. A
// pull attempt would surface as 404 here because the sandbox has no registry.
func postJSON(t *testing.T, handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestCreateContainerValidatesBeforePull(t *testing.T) {
	useIsolatedDataDir(t)
	cases := map[string]string{
		"bad name":         `{"Image":"nginx","Hostname":"bad name!"}`,
		"bad restart":      `{"Image":"nginx","HostConfig":{"RestartPolicy":{"Name":"forever"}}}`,
		"privileged":       `{"Image":"nginx","HostConfig":{"Privileged":true}}`,
		"relative workdir": `{"Image":"nginx","WorkingDir":"app"}`,
		"bad dns":          `{"Image":"nginx","HostConfig":{"DNS":["not-an-ip"]}}`,
		"negative memory":  `{"Image":"nginx","HostConfig":{"Memory":-1}}`,
		"bad reference":    `{"Image":"nginx/../etc"}`,
		"unknown field":    `{"Image":"nginx","NotAField":true}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			rec := postJSON(t, handleContainersCreate, body)
			if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 400 or 403 (body %s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCreateContainerRejectsUnknownFieldsStrictly(t *testing.T) {
	useIsolatedDataDir(t)
	rec := postJSON(t, handleContainersCreate, `{"Image":"nginx"} {"Image":"other"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("two JSON objects accepted: status %d", rec.Code)
	}
}

func TestReplicaCreateValidatesBeforePull(t *testing.T) {
	useIsolatedDataDir(t)
	cases := map[string]string{
		"bad restart":   `{"image":"nginx","restart":"forever"}`,
		"bad reference": `{"image":"nginx/../etc"}`,
		"bad protocol":  `{"image":"nginx","ports":[{"target_port":80,"protocol":"sctp"}]}`,
		"bad port":      `{"image":"nginx","ports":[{"target_port":70000}]}`,
		"bad memory":    `{"image":"nginx","memory":"lots"}`,
		"negative cpus": `{"image":"nginx","cpus":-1}`,
		"bad service":   `{"image":"nginx","service_name":"bad name!"}`,
		"unknown field": `{"image":"nginx","bogus":1}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			rec := postJSON(t, handleReplicaCreate, body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
		})
	}
}

// --- HIGH-11: rate limiting ---------------------------------------------------

func TestRateLimiterBoundsNonLoopbackClients(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	limited := rateLimiter(ok)

	const attempts = 200
	start := time.Now()
	accepted := 0
	for i := 0; i < attempts; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.10:4000"
		rec := httptest.NewRecorder()
		limited.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			accepted++
		} else if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	// Burst of 50 plus the refill rate (25/s) over the elapsed time.
	allowed := 50 + int(time.Since(start).Seconds()*25) + 1
	if accepted > allowed {
		t.Fatalf("accepted %d of %d requests, limit allows about %d", accepted, attempts, allowed)
	}
	if accepted == attempts {
		t.Fatal("rate limiter never rejected a flood from a non-loopback client")
	}
}

func TestRateLimiterExemptsLoopback(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	limited := rateLimiter(ok)
	for i := 0; i < 120; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:4000"
		rec := httptest.NewRecorder()
		limited.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback request %d rejected with %d", i, rec.Code)
		}
	}
}

// --- HIGH-11: bounded exec output and log tail --------------------------------

func TestBoundedOutputStopsAtLimit(t *testing.T) {
	remaining := int64(16)
	out := &boundedOutput{remaining: &remaining}
	if _, err := out.Write([]byte("0123456789")); err != nil {
		t.Fatalf("first write rejected: %v", err)
	}
	if _, err := out.Write([]byte("0123456789")); err == nil {
		t.Fatal("write beyond the output budget was accepted")
	}
	if got := len(out.String()); got != 10 {
		t.Fatalf("buffered %d bytes, want 10", got)
	}
}

func TestReadBoundedLogTailRespectsLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	data := bytes.Repeat([]byte("line of log output\n"), 1000)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	const limit = 512
	// Without a tail count an oversized log must be refused, not truncated.
	if _, err := readBoundedLogTail(f, int64(len(data)), 0, limit); err == nil {
		t.Fatal("oversized full log returned without error")
	}
	// A tail request is served within the limit.
	got, err := readBoundedLogTail(f, int64(len(data)), 2, limit)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(got)) > limit {
		t.Fatalf("log tail returned %d bytes, limit %d", len(got), limit)
	}
}

func TestRequireClusterTLSRejectsPlaintext(t *testing.T) {
	reached := false
	h := requireClusterTLS(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	plain := httptest.NewRequest(http.MethodGet, "/cluster/containers", nil)
	rec := httptest.NewRecorder()
	h(rec, plain)
	if rec.Code != http.StatusForbidden || reached {
		t.Fatalf("plaintext cluster request: code=%d reached=%v, want 403 and not reached", rec.Code, reached)
	}

	secure := httptest.NewRequest(http.MethodGet, "/cluster/containers", nil)
	secure.TLS = &tls.ConnectionState{}
	rec = httptest.NewRecorder()
	h(rec, secure)
	if rec.Code != http.StatusOK || !reached {
		t.Fatalf("TLS cluster request: code=%d reached=%v, want 200 and reached", rec.Code, reached)
	}
}
