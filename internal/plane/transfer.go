package plane

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
)

// LocationTarget issues a GET for an API path and returns the redirect target
// without following it. Plane returns attachment downloads as a 302 to a
// pre-signed object-store URL, so the Location header is the only way to expose
// a usable link without re-uploading the file.
func (c *Client) LocationTarget(ctx context.Context, path string) (string, error) {
	if c.APIKey == "" {
		return "", errors.New("Plane API key is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Origin+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-API-Key", c.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "plane-mcp-go/1.0")

	resp, err := noRedirectClient(c.HTTP).Do(req)
	if err != nil {
		return "", fmt.Errorf("Plane attachment redirect: %w", redactError(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))

	if loc := resp.Header.Get("Location"); loc != "" {
		return loc, nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return "", fmt.Errorf("Plane returned the attachment inline (HTTP %d) instead of a redirect", resp.StatusCode)
	}
	return "", &APIError{
		Status:  resp.StatusCode,
		Method:  http.MethodGet,
		Path:    path,
		Message: http.StatusText(resp.StatusCode),
	}
}

// FetchURL downloads an absolute URL. Only the scheme/host is logged, so
// pre-signed query strings and their signatures never reach the logs.
func (c *Client) FetchURL(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", redactQuery(rawURL), redactError(err))
	}
	req.Header.Set("User-Agent", "plane-mcp-go/1.0")
	if c.Debug {
		c.Logger.Printf("download GET %s", redactQuery(rawURL))
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// net/http errors embed the full URL, including the pre-signed query
		// string, so the message is redacted before it can reach a tool result.
		return nil, fmt.Errorf("download %s: %w", redactQuery(rawURL), redactError(err))
	}
	defer resp.Body.Close()
	// Read one byte past the cap so a truncated body is detectable: a silent
	// cut would let the caller store or upload a partial file as if complete.
	const maxDownload = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, fmt.Errorf("read download body: %w", err)
	}
	if len(data) > maxDownload {
		return nil, fmt.Errorf("download %s exceeds the %d byte limit", redactQuery(rawURL), maxDownload)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download %s failed: HTTP %d", redactQuery(rawURL), resp.StatusCode)
	}
	return data, nil
}

// PostFormFile uploads one file plus the pre-signed policy fields to an object
// store using multipart/form-data. This is the second step of Plane's
// three-step attachment flow (initiate → upload → confirm by reading back).
func (c *Client) PostFormFile(
	ctx context.Context,
	rawURL string,
	fields map[string]string,
	fileField, fileName string,
	content []byte,
) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		// "key" and the policy fields must precede the file part.
		if err := mw.WriteField(k, v); err != nil {
			return fmt.Errorf("encode upload field %s: %w", k, err)
		}
	}
	part, err := mw.CreateFormFile(fileField, fileName)
	if err != nil {
		return fmt.Errorf("encode upload file: %w", err)
	}
	if _, err := part.Write(content); err != nil {
		return fmt.Errorf("write upload payload: %w", err)
	}
	if err := mw.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, &buf)
	if err != nil {
		return fmt.Errorf("upload %s: %w", redactQuery(rawURL), redactError(err))
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("User-Agent", "plane-mcp-go/1.0")
	if c.Debug {
		c.Logger.Printf("upload POST %s type=%s size=%d", redactQuery(rawURL), fields["Content-Type"], len(content))
	}
	// The upload is a write: never let Go convert it to a GET by following a
	// redirect, and treat any 3xx as a failed upload instead of a success.
	resp, err := noRedirectClient(c.HTTP).Do(req)
	if err != nil {
		return fmt.Errorf("upload to object store: %w", redactError(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("object store redirected the upload (HTTP %d to %s); "+
			"the file was not stored, so the attachment is incomplete",
			resp.StatusCode, redactQuery(resp.Header.Get("Location")))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upload to object store failed: HTTP %d: %s",
			resp.StatusCode, truncate(string(body), 300))
	}
	return nil
}

// noRedirectClient copies an HTTP client with redirects disabled, sharing its
// transport and cookie jar.
func noRedirectClient(base *http.Client) *http.Client {
	cp := *base
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// redactError strips URL query strings from a transport error so pre-signed
// signatures cannot leak into tool output or logs.
func redactError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	var b strings.Builder
	for i := 0; i < len(msg); {
		if msg[i] == '?' {
			j := i + 1
			for j < len(msg) && !strings.ContainsRune(" \t\"'>", rune(msg[j])) {
				j++
			}
			if j > i+1 {
				b.WriteString("?redacted")
				i = j
				continue
			}
		}
		b.WriteByte(msg[i])
		i++
	}
	return errors.New(b.String())
}

// Filename returns the last path segment of a URL or file path.
func Filename(p string) string {
	if u, err := url.Parse(p); err == nil && u.Path != "" {
		p = u.Path
	}
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		p = p[i+1:]
	}
	if p == "" {
		return "attachment"
	}
	return p
}
