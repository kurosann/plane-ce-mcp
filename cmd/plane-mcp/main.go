// Command plane-mcp runs a Plane Community Edition MCP server over stdio or
// Streamable HTTP.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/kurosann/plane-ce-mcp/internal/mcp"
	"github.com/kurosann/plane-ce-mcp/internal/plane"
	"github.com/kurosann/plane-ce-mcp/internal/tools"
)

// defaultVersion is what a plain `go build` reports; release builds override it
// with -ldflags "-X main.version=1.2.3".
const defaultVersion = "1.0.2"

// version is resolved in main: an injected value wins, otherwise the module
// version recorded by `go install module@vX.Y.Z` is used.
var version = defaultVersion

// effectiveVersion prefers a -ldflags value and falls back to the module
// version Go records in the build info. `go install pkg@vX.Y.Z` cannot pass
// ldflags, so without this fallback that install path reports defaultVersion
// no matter which release was installed.
func effectiveVersion() string {
	if version != defaultVersion {
		return version
	}
	if v := moduleVersion(); v != "" {
		return v
	}
	return version
}

func moduleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return normalizeModuleVersion(info.Main.Version)
}

// normalizeModuleVersion turns a build-info version into what -version prints.
// The "v" prefix of a release tag is dropped, and so is the "+dirty" build
// metadata a local `go build` adds on a modified tree: callers want a version,
// not a VCS status report. Unusable stamps ("(devel)", empty) yield "" so the
// caller keeps its own default.
func normalizeModuleVersion(raw string) string {
	raw = strings.TrimPrefix(raw, "v")
	if i := strings.IndexByte(raw, '+'); i >= 0 {
		raw = raw[:i]
	}
	if raw == "" || raw == "(devel)" {
		return ""
	}
	return raw
}

const instructions = `Plane Community Edition MCP server.

Plane CE exposes two APIs and this server picks the right one for every tool:
  * /api/v1 with a Personal Access Token — projects, work items, cycles,
    modules, states, labels, intake, comments, links, activities, attachments,
    relations.
  * /api (internal app API) with a browser session — pages, page content,
    page archiving/duplication, archived work items and work-item archiving.
    These tools return a configuration hint instead of a 401/404 when
    PLANE_SESSION_EMAIL/PLANE_SESSION_PASSWORD are missing.

Version 0.25+ of the CE API does not support PQL or structured filters: use
list_work_items with client-side filters (state_id, priority, assignee_id,
label_id, name_contains) or search_work_items, and read get_pql_reference.

Pages live in project scope only; workspace pages and work-item/page links do
not exist on CE. A page that has a parent is hidden from page lists and from
get_page by the CE querysets, so move_page requires confirm_nesting=true and
parent_id=null restores the page to the project root.`

func main() {
	version = effectiveVersion()

	var (
		transport = flag.String("transport", envOr("PLANE_MCP_TRANSPORT", "stdio"), "transport: stdio or http")
		addr      = flag.String("addr", envOr("PLANE_MCP_ADDR", "127.0.0.1:8080"), "listen address for -transport=http")
		token     = flag.String("token", os.Getenv("PLANE_MCP_HTTP_TOKEN"), "bearer token required by -transport=http (empty disables auth)")
		showTools = flag.Bool("list-tools", false, "print the tool catalog as JSON and exit")
		showVer   = flag.Bool("version", false, "print the version and exit")
	)
	flag.Parse()

	// A flag that was typed on the command line is worth commenting on: -addr
	// and -token only shape the HTTP transport, and passing them alone looks
	// like a server that never starts listening.
	setFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	if *showVer {
		fmt.Println(version)
		return
	}

	if *showTools {
		// Listing the catalog must work without credentials, so it runs before
		// configuration is loaded or validated.
		server := mcp.NewServer(mcp.ServerInfo{Name: "plane-ce-mcp", Version: version, Title: "Plane CE"})
		server.Instructions = instructions
		tools.RegisterAll(server, tools.Deps{})
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(catalog(server))
		return
	}

	logger := log.New(os.Stderr, "plane-mcp ", log.LstdFlags|log.Lmsgprefix)
	cfg, err := plane.LoadConfig()
	if err != nil {
		logger.Printf("configuration error: %v", err)
		logger.Printf("required: PLANE_BASE_URL, PLANE_API_KEY, PLANE_WORKSPACE_SLUG")
		os.Exit(2)
	}

	client := plane.NewClient(cfg)
	client.Logger = logger
	app := plane.NewAppClient(cfg)
	app.Logger = logger

	server := mcp.NewServer(mcp.ServerInfo{
		Name:    "plane-ce-mcp",
		Version: version,
		Title:   "Plane CE",
	})
	server.Instructions = instructions
	server.ReadOnly = cfg.ReadOnly
	server.Logger = logger

	tools.RegisterAll(server, tools.Deps{
		Client:         client,
		App:            app,
		DefaultProject: cfg.DefaultProjectID,
		Workspace:      cfg.Workspace,
	})

	if *showTools {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(catalog(server))
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Printf("workspace=%s base=%s tools=%d read_only=%v session=%s",
		cfg.Workspace, cfg.BaseURL, server.ToolCount(), cfg.ReadOnly, app.SessionStatus())

	if *transport == "stdio" && (setFlags["addr"] || setFlags["token"]) {
		logger.Printf("note: -addr and -token only apply to -transport=http; continuing on stdio")
	}

	switch *transport {
	case "stdio":
		if err := server.ServeStdio(ctx); err != nil && ctx.Err() == nil {
			logger.Printf("stdio transport stopped: %v", err)
			os.Exit(1)
		}
	case "http":
		if err := serveHTTP(ctx, server, *addr, *token, logger); err != nil {
			logger.Printf("http transport stopped: %v", err)
			os.Exit(1)
		}
	default:
		logger.Printf("unknown -transport %q (use stdio or http)", *transport)
		os.Exit(2)
	}
}

// serveHTTP runs the Streamable HTTP transport until the context is cancelled.
func serveHTTP(ctx context.Context, server *mcp.Server, addr, token string, logger *log.Logger) error {
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           server.HTTPHandler(token),
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout bounds the whole request read, body included: without it a
		// client can send headers and then dribble a body forever, holding a
		// connection even though the body size is capped.
		ReadTimeout: 60 * time.Second,
		IdleTimeout: 120 * time.Second,
		// No WriteTimeout: a tool call may legitimately wait out Plane's
		// throttling budget (75s) before the response is written.
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Printf("listening on http://%s/mcp (health: /healthz)", addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// catalog renders the tool list for -list-tools, which makes the CE surface
// auditable without an MCP client.
func catalog(server *mcp.Server) []map[string]any {
	list := server.Tools()
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		entry := map[string]any{
			"name":         t.Name,
			"title":        t.Title,
			"description":  t.Description,
			"read_only":    t.ReadOnly,
			"destructive":  t.Destructive,
			"input_schema": t.InputSchema,
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i]["name"].(string) < out[j]["name"].(string)
	})
	return out
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
