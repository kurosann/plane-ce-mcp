package plane

import "testing"

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{in: "https://plane.example.com", want: "https://plane.example.com"},
		{in: "https://plane.example.com/", want: "https://plane.example.com"},
		{in: "https://plane.example.com/api/v1", want: "https://plane.example.com"},
		{in: "https://plane.example.com/api/v1/", want: "https://plane.example.com"},
		{in: "https://plane.example.com/api", want: "https://plane.example.com"},
		{in: "plane.example.com", want: "https://plane.example.com"},
		{in: "http://10.0.0.5:8080", want: "http://10.0.0.5:8080"},
		{in: "https://example.com/plane", want: "https://example.com/plane"},
		{in: "https://example.com/plane/api/v1", want: "https://example.com/plane"},
		{in: "", wantErr: true},
		{in: "ftp://plane.example.com", wantErr: true},
	}
	for _, c := range cases {
		got, err := NormalizeBaseURL(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("NormalizeBaseURL(%q) = %q, want error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeBaseURL(%q) unexpected error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDecodePage(t *testing.T) {
	bare, err := DecodePage([]any{map[string]any{"id": "1"}})
	if err != nil {
		t.Fatalf("bare array: %v", err)
	}
	if bare.Count != 1 || len(bare.Results) != 1 {
		t.Fatalf("bare array not normalized: %+v", bare)
	}

	paged, err := DecodePage(map[string]any{
		"results":           []any{map[string]any{"id": "1"}},
		"count":             float64(1),
		"total_count":       float64(9),
		"next_cursor":       "1000:1:0",
		"next_page_results": true,
	})
	if err != nil {
		t.Fatalf("paged: %v", err)
	}
	if paged.TotalCount != 9 || paged.NextCursor != "1000:1:0" || !paged.HasMore() {
		t.Fatalf("paged not normalized: %+v", paged)
	}

	if _, err := DecodePage("nope"); err == nil {
		t.Fatal("expected an error for a scalar body")
	}
}

func TestCleanBodyDropsNils(t *testing.T) {
	got, ok := cleanBody(map[string]any{
		"a": nil, "b": "", "c": map[string]any{"d": nil, "e": 1},
	}).(map[string]any)
	if !ok {
		t.Fatal("cleanBody did not return a map")
	}
	if _, exists := got["a"]; exists {
		t.Error("nil value was not dropped")
	}
	if v, exists := got["b"]; !exists || v != "" {
		t.Error("empty string should be preserved")
	}
	inner, _ := got["c"].(map[string]any)
	if _, exists := inner["d"]; exists {
		t.Error("nested nil was not dropped")
	}
	if inner["e"] != 1 {
		t.Error("nested value lost")
	}
}

func TestExtractMessage(t *testing.T) {
	cases := map[string]string{
		`{"error":"Page not found."}`:                     "Page not found.",
		`{"detail":"Authentication credentials invalid"}`: "Authentication credentials invalid",
		`{"errors":{"name":["required"]}}`:                "name: [required]",
		`{"pql":"bad"}`:                                   `{"pql":"bad"}`,
	}
	for body, want := range cases {
		if got := extractMessage([]byte(body)); got != want {
			t.Errorf("extractMessage(%s) = %q, want %q", body, got, want)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	if d, ok := parseRetryAfter("2"); !ok || d.Seconds() != 2 {
		t.Errorf("parseRetryAfter(2) = %v, %v", d, ok)
	}
	if _, ok := parseRetryAfter(""); ok {
		t.Error("parseRetryAfter(empty) should report no usable value")
	}
	if d, ok := parseRetryAfter("60"); !ok || d.Seconds() != 60 {
		t.Errorf("parseRetryAfter(60) = %v, %v; a one-minute hint must not shrink to 1s", d, ok)
	}
	if d, ok := parseRetryAfter("7200"); !ok || d.Hours() != 1 {
		t.Errorf("parseRetryAfter(7200) = %v, %v; expected a one-hour clamp", d, ok)
	}
}

func TestFilename(t *testing.T) {
	cases := map[string]string{
		"https://example.com/files/report.pdf": "report.pdf",
		"https://example.com/files/":           "attachment",
		"/tmp/dir/data.csv":                    "data.csv",
		"plain.txt":                            "plain.txt",
		"":                                     "attachment",
	}
	for in, want := range cases {
		if got := Filename(in); got != want {
			t.Errorf("Filename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAppClientAvailability(t *testing.T) {
	off := NewAppClient(Config{BaseURL: "https://x"})
	if off.Available() {
		t.Error("client without session credentials should be unavailable")
	}
	if off.SessionStatus() == "enabled" {
		t.Error("status should describe the disabled state")
	}

	withPassword := NewAppClient(Config{BaseURL: "https://x", SessionEmail: "a@b.c", SessionPassword: "pw"})
	if !withPassword.Available() {
		t.Error("email+password should enable the session client")
	}

	withCookie := NewAppClient(Config{BaseURL: "https://x", SessionCookie: "abc"})
	if !withCookie.Available() {
		t.Error("session cookie should enable the session client")
	}
}
