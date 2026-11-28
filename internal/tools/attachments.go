package tools

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/kurosann/plane-mcp-go/internal/mcp"
	"github.com/kurosann/plane-mcp-go/internal/plane"
)

const (
	// maxUploadSize mirrors Plane's practical attachment ceiling for MCP use.
	maxUploadSize = 25 << 20 // 25 MiB
	// maxTextRead caps how much of a text attachment is returned to the model.
	maxTextRead = 1 << 20 // 1 MiB
	// maxImageRead caps image attachments returned inline.
	maxImageRead = 5 << 20 // 5 MiB
)

var textExtensions = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv",
	".html": "text/html", ".htm": "text/html", ".xml": "text/xml",
	".json": "application/json", ".yaml": "application/yaml", ".yml": "application/yaml",
	".log": "text/plain", ".go": "text/plain", ".py": "text/plain",
	".js": "text/plain", ".ts": "text/plain", ".sql": "text/plain",
}

var imageExtensions = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp",
}

// guessContentType picks a MIME type from the file name, defaulting to binary.
func guessContentType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ct, ok := imageExtensions[ext]; ok {
		return ct
	}
	if ct, ok := textExtensions[ext]; ok {
		return ct
	}
	if ext == ".pdf" {
		return "application/pdf"
	}
	return "application/octet-stream"
}

// assertFetchableURL blocks obviously unsafe fetch targets (this server runs on
// the user's machine). Self-hosted Plane instances on private networks remain
// usable because only loopback and link-local metadata addresses are refused.
func assertFetchableURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url must be http(s), got %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("url has no host")
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		// A host that only resolves inside a private network is the user's own
		// business; let the request itself decide.
		return nil
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return fmt.Errorf("refusing to fetch %s: it resolves to a loopback/link-local address (%s)", host, ip)
		}
	}
	return nil
}

func registerAttachments(r *Registry) {
	base := func(extra map[string]any) map[string]any {
		return workItemScoped(extra)
	}

	r.tool(ToolOpts{
		Name:        "list_work_item_attachments",
		Title:       "List attachments",
		Description: "List the attachments of a work item.",
		ReadOnly:    true,
		Schema:      mcp.Obj(base(nil), "work_item_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		raw, err := d.Client.Get(ctx.GoCtx, projectPath(pid, "work-items", seg(wid), "attachments")+"/", nil)
		if err != nil {
			return nil, err
		}
		if list, ok := raw.([]any); ok {
			return map[string]any{"results": list, "count": len(list)}, nil
		}
		return raw, nil
	})

	r.tool(ToolOpts{
		Name:  "get_work_item_attachment_download_url",
		Title: "Get attachment download URL",
		Description: "Return a time-limited pre-signed URL for an attachment (openable without Plane credentials). " +
			"Plane answers the attachment endpoint with a 302 to object storage; the redirect target is what is returned.",
		ReadOnly: true,
		Schema: mcp.Obj(base(map[string]any{
			"attachment_id": mcp.S("Attachment UUID."),
		}), "work_item_id", "attachment_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		aid, err := id(a, "attachment_id")
		if err != nil {
			return nil, err
		}
		path := d.Client.WorkspacePath("projects", seg(pid), "work-items", seg(wid), "attachments", seg(aid)) + "/"
		link, err := d.Client.LocationTarget(ctx.GoCtx, path)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"download_url":  link,
			"attachment_id": aid,
			"expires_note":  "pre-signed object-storage URL, typically valid for about an hour",
		}, nil
	})

	r.tool(ToolOpts{
		Name:  "upload_work_item_attachment",
		Title: "Upload attachment",
		Description: "Attach a file to a work item. Provide file_path (a file on this machine), url (fetched first) " +
			"or text (uploaded as inline content). Plane's three-step flow is used: initiate, upload to object storage, " +
			"then verify by reading the attachment list.",
		Schema: mcp.Obj(base(map[string]any{
			"file_path":  mcp.S("Absolute path of a local file to upload."),
			"url":        mcp.S("Publicly reachable URL to download and attach."),
			"text":       mcp.S("Inline text content to attach as a .txt/.md file."),
			"name":       mcp.S("Attachment file name (defaults to the source name)."),
			"media_type": mcp.S("MIME type override, e.g. text/csv."),
		}), "work_item_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}

		var (
			content []byte
			name    string
			mime    string
		)
		nameArg := str(a, "name", "")
		mimeArg := str(a, "media_type", "")

		switch {
		case a.Has("file_path"):
			path, _ := a.String("file_path")
			info, err := os.Stat(path)
			if err != nil {
				return nil, fmt.Errorf("read file_path: %w", err)
			}
			if info.IsDir() {
				return nil, fmt.Errorf("file_path %q is a directory", path)
			}
			if info.Size() > maxUploadSize {
				return nil, fmt.Errorf("file is %d bytes, the MCP limit is %d", info.Size(), maxUploadSize)
			}
			content, err = os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("read file_path: %w", err)
			}
			name = filepath.Base(path)
		case a.Has("url"):
			src, _ := a.String("url")
			if err := assertFetchableURL(src); err != nil {
				return nil, err
			}
			content, err = d.Client.FetchURL(ctx.GoCtx, src)
			if err != nil {
				return nil, err
			}
			name = plane.Filename(src)
		case a.Has("text"):
			text, _ := a.String("text")
			content = []byte(text)
			name = "attachment.txt"
		default:
			return nil, fmt.Errorf("supply one of file_path, url or text")
		}

		if len(content) == 0 {
			return nil, fmt.Errorf("refusing to upload empty content")
		}
		if len(content) > maxUploadSize {
			return nil, fmt.Errorf("content is %d bytes, the MCP limit is %d", len(content), maxUploadSize)
		}
		if nameArg != "" {
			name = nameArg
		}
		mime = mimeArg
		if mime == "" {
			mime = guessContentType(name)
		}

		created, err := uploadAttachment(ctx, d, pid, wid, name, mime, content)
		if err != nil {
			return nil, err
		}
		out := map[string]any{
			"uploaded":   true,
			"name":       name,
			"size":       len(content),
			"media_type": mime,
			"attachment": created,
		}
		// Surface the verification verdict at the top level: a file that Plane
		// does not list back is still a problem the caller has to see.
		if m, ok := created.(map[string]any); ok {
			if v, ok := m["verified"].(bool); ok {
				out["verified"] = v
			}
			if w := asText(m["warning"]); w != "" {
				out["warning"] = w
			}
		}
		return out, nil
	})

	r.tool(ToolOpts{
		Name:        "delete_work_item_attachment",
		Title:       "Delete attachment",
		Description: "Delete an attachment from a work item.",
		Destructive: true,
		Schema: mcp.Obj(base(map[string]any{
			"attachment_id": mcp.S("Attachment UUID."),
		}), "work_item_id", "attachment_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		aid, err := id(a, "attachment_id")
		if err != nil {
			return nil, err
		}
		path := projectPath(pid, "work-items", seg(wid), "attachments", seg(aid)) + "/"
		if _, err := d.Client.Delete(ctx.GoCtx, path, nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "attachment_id": aid}, nil
	})

	r.tool(ToolOpts{
		Name:  "read_work_item_attachment",
		Title: "Read attachment",
		Description: "Download an attachment and return its content: text files as text, PNG/JPEG/GIF/WEBP images as " +
			"an image block. Other binary formats are not readable through MCP; use get_work_item_attachment_download_url.",
		ReadOnly: true,
		Schema: mcp.Obj(base(map[string]any{
			"attachment_id": mcp.S("Attachment UUID."),
		}), "work_item_id", "attachment_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		aid, err := id(a, "attachment_id")
		if err != nil {
			return nil, err
		}

		meta, err := fetchAttachmentMeta(ctx, d, pid, wid, aid)
		if err != nil {
			return nil, err
		}
		name, mime := meta.name, meta.mime

		path := d.Client.WorkspacePath("projects", seg(pid), "work-items", seg(wid), "attachments", seg(aid)) + "/"
		link, err := d.Client.LocationTarget(ctx.GoCtx, path)
		if err != nil {
			return nil, err
		}
		content, err := d.Client.FetchURL(ctx.GoCtx, link)
		if err != nil {
			return nil, err
		}

		if data, ok := imageExtensions[strings.ToLower(filepath.Ext(name))]; ok {
			if len(content) > maxImageRead {
				return nil, fmt.Errorf("image %q is %d bytes; the readable limit is %d", name, len(content), maxImageRead)
			}
			if mime == "" || mime == "application/octet-stream" {
				mime = data
			}
			return mcp.Output(
				mcp.TextBlock(fmt.Sprintf("attachment %s (%s, %d bytes)", name, mime, len(content))),
				mcp.ImageBlock(base64.StdEncoding.EncodeToString(content), mime),
			), nil
		}

		if !isTextLike(name, mime, content) {
			return mcp.Output(mcp.TextBlock(fmt.Sprintf(
				"attachment %s (%s, %d bytes) is binary and cannot be read as text; "+
					"call get_work_item_attachment_download_url for a pre-signed link.",
				name, mime, len(content)))), nil
		}
		truncated := false
		if len(content) > maxTextRead {
			content = content[:maxTextRead]
			truncated = true
		}
		body := string(content)
		header := fmt.Sprintf("attachment %s (%s, %d bytes)%s", name, mime, len(content),
			map[bool]string{true: " — truncated", false: ""}[truncated])
		return mcp.Output(mcp.TextBlock(header + "\n\n" + body)), nil
	})
}

// attachmentMeta is the subset of attachment metadata the tools need.
type attachmentMeta struct {
	name string
	mime string
	size int
}

// attachmentMeta reads name/size/type from the attachment list, because the
// attachment detail endpoint answers with a redirect rather than JSON.
func fetchAttachmentMeta(ctx mcp.Context, d Deps, pid, wid, aid string) (attachmentMeta, error) {
	raw, err := d.Client.Get(ctx.GoCtx, projectPath(pid, "work-items", seg(wid), "attachments")+"/", nil)
	if err != nil {
		return attachmentMeta{}, err
	}
	list, ok := raw.([]any)
	if !ok {
		return attachmentMeta{}, fmt.Errorf("unexpected attachment list response")
	}
	for _, entry := range list {
		m, ok := entry.(map[string]any)
		if !ok || asText(m["id"]) != aid {
			continue
		}
		meta := attachmentMeta{name: aid}
		if attrs, ok := m["attributes"].(map[string]any); ok {
			if v := asText(attrs["name"]); v != "" {
				meta.name = v
			}
			if v := asText(attrs["type"]); v != "" {
				meta.mime = v
			}
			meta.size = int(asInt64(attrs["size"]))
		}
		if meta.name == aid {
			if v := asText(m["name"]); v != "" {
				meta.name = v
			}
		}
		return meta, nil
	}
	return attachmentMeta{}, fmt.Errorf("attachment %q was not found on work item %q", aid, wid)
}

// isTextLike reports whether content should be returned as text. A NUL byte or
// invalid UTF-8 marks the payload as binary regardless of the declared type.
func isTextLike(name, mime string, content []byte) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if _, ok := textExtensions[ext]; ok {
		return true
	}
	if strings.HasPrefix(mime, "text/") || strings.HasSuffix(mime, "json") ||
		strings.HasSuffix(mime, "xml") || strings.HasSuffix(mime, "yaml") {
		return true
	}
	if len(content) > 4096 {
		content = content[:4096]
	}
	return utf8.Valid(content) && !strings.ContainsRune(string(content), 0)
}

// uploadAttachment performs Plane's three-step attachment flow and returns the
// stored attachment object.
func uploadAttachment(ctx mcp.Context, d Deps, pid, wid, name, mime string, content []byte) (any, error) {
	path := projectPath(pid, "work-items", seg(wid), "attachments") + "/"
	raw, err := d.Client.Post(ctx.GoCtx, path, nil, map[string]any{
		"name": name,
		"type": mime,
		"size": len(content),
	})
	if err != nil {
		return nil, err
	}
	init, err := decodeMap(raw)
	if err != nil {
		return nil, err
	}
	upload, ok := init["upload_data"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Plane did not return upload_data for the attachment")
	}
	target := asText(upload["url"])
	if target == "" {
		return nil, fmt.Errorf("Plane returned an empty upload URL")
	}
	fields := map[string]string{}
	if raw, ok := upload["fields"].(map[string]any); ok {
		for k, v := range raw {
			fields[k] = asText(v)
		}
	}
	if _, ok := fields["Content-Type"]; !ok {
		fields["Content-Type"] = mime
	}

	if err := d.Client.PostFormFile(ctx.GoCtx, target, fields, "file", name, content); err != nil {
		return nil, err
	}

	// The S3 upload has no JSON reply; the asset must then be marked uploaded,
	// otherwise Plane keeps is_uploaded=false and answers the download endpoint
	// with 400 "The asset is not uploaded." and hides it from the attachment list.
	attachmentID := asText(init["asset_id"])
	if att, ok := init["attachment"].(map[string]any); ok {
		if idv := asText(att["id"]); idv != "" {
			attachmentID = idv
		}
	}
	if attachmentID == "" {
		// Only a pre-signed slot was created; nothing is attached to the work
		// item yet. Returning success here would report a file that the user
		// cannot see in Plane.
		return nil, fmt.Errorf(
			"Plane accepted the upload request but returned no attachment id, so the file is not attached "+
				"(response fields: %s)", summarizeKeys(init))
	}
	finalizePath := projectPath(pid, "work-items", seg(wid), "attachments", seg(attachmentID)) + "/"
	if _, err := d.Client.Patch(ctx.GoCtx, finalizePath, nil, map[string]any{
		"attributes": map[string]any{"name": name, "type": mime, "size": len(content)},
	}); err != nil {
		return nil, fmt.Errorf("mark attachment uploaded: %w", err)
	}
	list, err := d.Client.Get(ctx.GoCtx, path, nil)
	if err != nil {
		return map[string]any{"attachment_id": attachmentID, "verified": false, "warning": err.Error()}, nil
	}
	if items, ok := list.([]any); ok {
		for _, entry := range items {
			if m, ok := entry.(map[string]any); ok && asText(m["id"]) == attachmentID {
				return map[string]any{"attachment": m, "verified": true}, nil
			}
		}
	}
	return map[string]any{"attachment_id": attachmentID, "verified": false}, nil
}
