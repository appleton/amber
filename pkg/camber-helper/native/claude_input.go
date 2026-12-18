package native

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"strings"
	"unicode/utf8"

	acpsdk "github.com/coder/acp-go-sdk"
)

type claudeMCP struct {
	Name, Type, Command, URL string
	Args                     []string
	Env, Headers             []struct{ Name, Value string }
}

// Do not put credentials from headers or environment values on the command
// line. The caller removes this private file after the initialize handshake.
func claudeMCPFile(servers []claudeMCP) (string, error) {
	configs := claudeJSON{}
	for _, m := range servers {
		if m.Name == "" || configs[m.Name] != nil {
			return "", acpsdk.NewInvalidParams("missing or duplicate MCP server name")
		}
		config := claudeJSON{}
		pairs := m.Env
		field := "env"
		switch m.Type {
		case "", "stdio":
			if m.Command == "" {
				return "", acpsdk.NewInvalidParams("MCP command is required")
			}
			config["type"], config["command"], config["args"] = "stdio", m.Command, append([]string{}, m.Args...)
		case "http", "sse":
			if m.URL == "" {
				return "", acpsdk.NewInvalidParams("MCP URL is required")
			}
			config["type"], config["url"] = m.Type, m.URL
			pairs, field = m.Headers, "headers"
		default:
			return "", acpsdk.NewInvalidParams("unsupported Claude MCP transport " + m.Type)
		}
		values := map[string]string{}
		for _, pair := range pairs {
			if _, ok := values[pair.Name]; ok || pair.Name == "" {
				return "", acpsdk.NewInvalidParams("missing or duplicate MCP " + field + " name")
			}
			values[pair.Name] = pair.Value
		}
		config[field] = values
		configs[m.Name] = config
	}
	file, err := os.CreateTemp("", "amber-claude-mcp-*.json")
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(file).Encode(claudeJSON{"mcpServers": configs})
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

type claudeBlock struct {
	Type, Text, Data, MimeType, URI string
	Resource                        struct {
		URI, MimeType, Blob string
		Text                *string
	}
}

func claudeText(text string) claudeJSON { return claudeJSON{"type": "text", "text": text} }

func claudeContent(blocks []claudeBlock) ([]claudeJSON, error) {
	var content, embedded []claudeJSON
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				content = append(content, claudeText(b.Text))
			}
			continue
		case "resource_link":
			if b.URI == "" {
				return nil, acpsdk.NewInvalidParams("missing resource URI")
			}
			content = append(content, claudeText(b.URI))
			continue
		case "resource":
			r := b.Resource
			if r.URI == "" {
				return nil, acpsdk.NewInvalidParams("missing embedded resource URI")
			}
			content = append(content, claudeText(r.URI))
			if r.Text == nil && (strings.HasPrefix(r.MimeType, "text/") || r.MimeType == "application/json") {
				decoded, err := base64.StdEncoding.DecodeString(r.Blob)
				if err != nil || !utf8.Valid(decoded) {
					return nil, acpsdk.NewInvalidParams("invalid Claude text resource")
				}
				text := string(decoded)
				r.Text = &text
			}
			if r.Text != nil {
				embedded = append(embedded, claudeText(fmt.Sprintf("\n<context ref=\"%s\">\n%s\n</context>", html.EscapeString(r.URI), *r.Text)))
				continue
			}
			b.MimeType, b.Data = r.MimeType, r.Blob
		case "image":
		default:
			return nil, acpsdk.NewInvalidParams("unsupported Claude prompt block " + b.Type)
		}
		kind := "image"
		switch b.MimeType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		case "application/pdf":
			kind = "document"
		default:
			return nil, acpsdk.NewInvalidParams("unsupported Claude media type " + b.MimeType)
		}
		if b.Data == "" {
			return nil, acpsdk.NewInvalidParams("empty Claude media block")
		}
		content = append(content, claudeJSON{"type": kind, "source": claudeJSON{"type": "base64", "media_type": b.MimeType, "data": b.Data}})
	}
	if len(content) == 0 {
		return nil, acpsdk.NewInvalidParams("empty Claude prompt")
	}
	return append(content, embedded...), nil
}
