package plane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sessionServer fakes the app API's auth handshake plus pages collection.
func sessionServer(t *testing.T, pages http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/get-csrf-token/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "csrftoken", Value: "csrf-value", Path: "/"})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"csrf_token":"csrf-value"}`))
	})
	mux.HandleFunc("/auth/sign-in/", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.PostFormValue("email") == "" {
			w.WriteHeader(400)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "session-id", Value: "session-value", Path: "/"})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/api/workspaces/ws/projects/pid/pages/", pages)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestAppClientRetriesThrottledRequests(t *testing.T) {
	var calls int
	srv := sessionServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			// The CE gateway throttles with HTTP 200 and an error envelope.
			_, _ = w.Write([]byte(`{"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}`))
			return
		}
		_, _ = w.Write([]byte(`[{"id":"page-1","name":"A page"}]`))
	})

	app := NewAppClient(Config{BaseURL: srv.URL, SessionEmail: "a@example.com", SessionPassword: "pw"})
	raw, err := app.Get(context.Background(), "workspaces/ws/projects/pid/pages/", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	pages, ok := raw.([]any)
	if !ok || len(pages) != 1 {
		t.Fatalf("payload = %v, want a one-element list", raw)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2 (one throttle, one success)", calls)
	}
}

func TestAppClientWithoutSessionIsInert(t *testing.T) {
	app := NewAppClient(Config{BaseURL: "http://127.0.0.1:1"})
	if app.Available() {
		t.Fatal("Available = true without any session credential")
	}
	if _, err := app.Get(context.Background(), "workspaces/ws/pages/", nil); err == nil {
		t.Fatal("expected an error when no session is configured")
	} else if err != ErrSessionNotConfigured {
		t.Errorf("error = %v, want ErrSessionNotConfigured", err)
	}
}

// A 301/302 on a write must fail loudly: Go would otherwise re-issue the POST as
// a GET and the tool would report success for a write that never happened.
func TestAppClientDoesNotDowngradeWritesOnRedirect(t *testing.T) {
	var landed int
	srv := sessionServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			http.Redirect(w, r, "/landing/", http.StatusFound)
			return
		}
		landed++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	app := NewAppClient(Config{BaseURL: srv.URL, SessionEmail: "a@example.com", SessionPassword: "pw"})
	_, err := app.Post(context.Background(), "workspaces/ws/projects/pid/pages/", map[string]any{"name": "x"})
	if err == nil {
		t.Fatal("a redirected write was reported as success")
	}
	ae, ok := err.(*APIError)
	if !ok || ae.Status != http.StatusFound {
		t.Fatalf("error = %v, want an APIError with status 302", err)
	}
	if landed != 0 {
		t.Errorf("the redirect target was fetched %d times; a redirected write must not be followed", landed)
	}
}

// Sign-in carries the password in the POST body. A 3xx must never be followed,
// because Go would replay those credentials to another origin.
func TestSignInDoesNotFollowRedirect(t *testing.T) {
	var leaked int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked++
		w.WriteHeader(200)
	}))
	defer target.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/auth/get-csrf-token/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "csrftoken", Value: "csrf-value", Path: "/"})
		_, _ = w.Write([]byte(`{"csrf_token":"csrf-value"}`))
	})
	mux.HandleFunc("/auth/sign-in/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/collect", http.StatusTemporaryRedirect)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	app := NewAppClient(Config{BaseURL: srv.URL, SessionEmail: "a@example.com", SessionPassword: "SECRET"})
	_, err := app.Get(context.Background(), "workspaces/ws/projects/pid/pages/", nil)
	if err == nil {
		t.Fatal("expected sign-in to fail on an unexpected redirect")
	}
	if leaked != 0 {
		t.Errorf("the redirect target received %d request(s); credentials were forwarded", leaked)
	}
	if !strings.Contains(err.Error(), "not forwarded") {
		t.Errorf("error = %v, want it to state that credentials were not forwarded", err)
	}
}

// Django answers a successful sign-in with a same-origin 302 that already sets
// the session cookie. Refusing that would make every page tool unusable against
// a real instance, so it must be accepted without re-sending the password.
func TestSignInAcceptsSameOriginRedirect(t *testing.T) {
	var signInHits int
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/get-csrf-token/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "csrftoken", Value: "csrf-value", Path: "/"})
		_, _ = w.Write([]byte(`{"csrf_token":"csrf-value"}`))
	})
	mux.HandleFunc("/auth/sign-in/", func(w http.ResponseWriter, r *http.Request) {
		signInHits++
		http.SetCookie(w, &http.Cookie{Name: "session-id", Value: "sid", Path: "/"})
		w.Header().Set("Location", "/")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/api/workspaces/ws/projects/pid/pages/", func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("session-id"); err != nil {
			t.Errorf("page request carried no session cookie: %v", err)
		}
		_, _ = w.Write([]byte(`[]`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	app := NewAppClient(Config{BaseURL: srv.URL, SessionEmail: "a@example.com", SessionPassword: "SECRET"})
	if _, err := app.Get(context.Background(), "workspaces/ws/projects/pid/pages/", nil); err != nil {
		t.Fatalf("same-origin sign-in redirect should be accepted: %v", err)
	}
	if signInHits != 1 {
		t.Errorf("sign-in POST was sent %d times; the redirect must not replay it", signInHits)
	}
}
