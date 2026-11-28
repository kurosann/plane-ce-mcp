package plane

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The object-store upload is a write; a redirect must be reported instead of
// being followed as a GET that looks successful.
func TestPostFormFileRefusesRedirect(t *testing.T) {
	var landed int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/landing/", http.StatusFound)
	}))
	defer srv.Close()
	landing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		landed++
		w.WriteHeader(200)
	}))
	defer landing.Close()

	c := NewClient(Config{BaseURL: "https://plane.example.com", APIKey: "k", Workspace: "ws", Timeout: 5 * time.Second})
	err := c.PostFormFile(context.Background(), srv.URL+"/upload/", map[string]string{"key": "v"}, "file", "a.txt", []byte("data"))
	if err == nil {
		t.Fatal("a redirected upload was reported as success")
	}
	if !strings.Contains(err.Error(), "redirected the upload") {
		t.Errorf("error = %v, want an explicit redirect failure", err)
	}
}

// Transport errors embed the full URL; pre-signed signatures must not survive.
func TestFetchURLErrorRedactsSignature(t *testing.T) {
	// Port 1 on loopback refuses connections, producing a *url.Error.
	c := NewClient(Config{BaseURL: "http://127.0.0.1:1", APIKey: "k", Workspace: "ws", Timeout: 2 * time.Second})
	rawURL := "http://127.0.0.1:1/bucket/note.txt?X-Amz-Signature=SECRET-SIGNATURE&X-Amz-Credential=abc"
	_, err := c.FetchURL(context.Background(), rawURL)
	if err == nil {
		t.Fatal("expected a network error")
	}
	if strings.Contains(err.Error(), "SECRET-SIGNATURE") || strings.Contains(err.Error(), "X-Amz-Credential") {
		t.Fatalf("error leaked the pre-signed query string: %v", err)
	}
	if !strings.Contains(err.Error(), "?redacted") {
		t.Errorf("error = %v, want the query replaced with ?redacted", err)
	}
}

func TestFetchURLRejectsNonSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
	}))
	defer srv.Close()
	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws", Timeout: 2 * time.Second})
	if _, err := c.FetchURL(context.Background(), srv.URL+"/x?token=abc"); err == nil {
		t.Fatal("a 403 download should fail")
	}
}

// A body that reaches the size cap must be reported as too large, not returned
// truncated as if the download had succeeded.
func TestFetchURLRejectsTruncatedDownload(t *testing.T) {
	const maxDownload = 32 << 20
	payload := bytes.Repeat([]byte("a"), maxDownload+16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	if _, err := c.FetchURL(context.Background(), srv.URL+"/file.bin"); err == nil {
		t.Fatal("expected an error for a download above the size limit")
	}
}

// A malformed URL can still carry a signature; the error must not echo it.
func TestFetchURLRedactsSignatureInRequestErrors(t *testing.T) {
	c := NewClient(Config{BaseURL: "https://plane.example.com", APIKey: "k", Workspace: "ws"})
	_, err := c.FetchURL(context.Background(), "http://127.0.0.1:1/%zz?X-Amz-Signature=SECRET_SIGNATURE")
	if err == nil {
		t.Fatal("expected an error for a malformed URL")
	}
	if strings.Contains(err.Error(), "SECRET_SIGNATURE") {
		t.Errorf("error leaked the signature: %v", err)
	}
}
