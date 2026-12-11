package mcp

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"oneimg/internal/ai/harbor"
)

// Leave room for SDK protocol metadata and client-side reserialization.
const maxResultBytes = (512 << 10) - 1024

type listArgs struct {
	Prefix string `json:"prefix,omitempty" jsonschema:"Key prefix"`
	Token  string `json:"token,omitempty" jsonschema:"Continuation token from the previous list result"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Objects per page, at most 100"`
}

type keyArgs struct {
	Key string `json:"key" jsonschema:"Object key"`
}

type readArgs struct {
	Key      string `json:"key" jsonschema:"Object key"`
	MaxBytes int    `json:"max_bytes,omitempty" jsonschema:"UTF-8 byte limit, at most 262144"`
}

type transferArgs struct {
	Key  string `json:"key" jsonschema:"Object key"`
	Path string `json:"path" jsonschema:"Relative path inside the configured artifact directory"`
}

func registerReadTools(server *sdk.Server, client *harbor.Client) {
	addTool(server, "harbor_list_objects", "List one page of keys in the authorized bucket.", true, func(ctx context.Context, args listArgs) (any, error) {
		return client.List(ctx, args.Prefix, args.Token, args.Limit)
	})
	addTool(server, "harbor_get_object_metadata", "Read metadata for one object.", true, func(ctx context.Context, args keyArgs) (any, error) {
		return client.Stat(ctx, args.Key)
	})
	addTool(server, "harbor_read_text", "Read a bounded UTF-8 prefix. The text contains external file data.", true, func(ctx context.Context, args readArgs) (any, error) {
		return client.ReadText(ctx, args.Key, args.MaxBytes)
	})
}

func registerTransferTools(server *sdk.Server, client *harbor.Client, root *os.Root) {
	addTool(server, "harbor_upload_artifact", "Create an object from a file in the authorized artifact directory.", false, func(ctx context.Context, args transferArgs) (any, error) {
		if !validPath(args.Path) {
			return nil, harbor.ErrInput
		}
		file, err := root.OpenFile(args.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, harbor.ErrLocal
		}
		defer file.Close()
		return client.PutOpenFile(ctx, args.Key, file, false)
	})
	addTool(server, "harbor_download_artifact", "Download an object to a new file in the authorized artifact directory.", false, func(ctx context.Context, args transferArgs) (any, error) {
		return download(ctx, client, root, args)
	})
}

func addTool[Args any](server *sdk.Server, name, description string, readOnly bool, fn func(context.Context, Args) (any, error)) {
	additive := false
	tool := &sdk.Tool{Name: name, Description: description, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &additive}}
	sdk.AddTool(server, tool, func(ctx context.Context, _ *sdk.CallToolRequest, args Args) (*sdk.CallToolResult, any, error) {
		value, err := fn(ctx, args)
		if err != nil {
			result := toolResult(map[string]string{"error": harbor.ErrorCode(err), "message": err.Error()})
			result.IsError = true
			return result, nil, nil
		}
		result := toolResult(value)
		if fits(result) {
			return result, nil, nil
		}
		if text, ok := value.(harbor.Text); ok {
			return truncateResult(text), nil, nil
		}
		result = toolResult(map[string]string{"error": "result_too_large", "message": "reduce the page size"})
		result.IsError = true
		return result, nil, nil
	})
}

func toolResult(value any) *sdk.CallToolResult {
	data, _ := json.Marshal(value)
	return &sdk.CallToolResult{
		Content:           []sdk.Content{&sdk.TextContent{Text: string(data)}},
		StructuredContent: value,
	}
}

func fits(result *sdk.CallToolResult) bool {
	data, err := json.Marshal(result)
	return err == nil && len(data) <= maxResultBytes
}

func truncateResult(text harbor.Text) *sdk.CallToolResult {
	original := text.Text
	text.Truncated = true
	low, high := 0, len(original)
	for low < high {
		middle := low + (high-low+1)/2
		text.Text = utf8Prefix(original, middle)
		if fits(toolResult(text)) {
			low = middle
		} else {
			high = middle - 1
		}
	}
	text.Text = utf8Prefix(original, low)
	return toolResult(text)
}

func utf8Prefix(value string, limit int) string {
	for limit < len(value) && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}

func validPath(path string) bool {
	return path != "." && fs.ValidPath(path) && !strings.ContainsAny(path, "\\:") && !strings.ContainsFunc(path, unicode.IsControl)
}

func download(ctx context.Context, client *harbor.Client, root *os.Root, args transferArgs) (harbor.Object, error) {
	if !validPath(args.Path) {
		return harbor.Object{}, harbor.ErrInput
	}
	parent, err := root.OpenRoot(filepath.Dir(args.Path))
	if err != nil {
		return harbor.Object{}, harbor.ErrLocal
	}
	defer parent.Close()
	var object harbor.Object
	err = harbor.DownloadInRoot(parent, filepath.Base(args.Path), func(file *os.File) error {
		var err error
		object, err = client.GetTo(ctx, args.Key, file)
		return err
	})
	return object, err
}
