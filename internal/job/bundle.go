package job

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

const MaxTextBytes = 128 << 10
const MaxFiles = 64

// Parts reads explicitly selected source files beneath root, including on machines without Git.
func Parts(prompt, root string, paths []string, metadata map[string]string) ([]protocol.Part, error) {
	parts := []protocol.Part{protocol.NewTextPart(prompt)}
	if len(paths) > MaxFiles {
		return nil, fmt.Errorf("bundle exceeds %d files", MaxFiles)
	}
	if len(paths) > 0 {
		if root == "" {
			root = "."
		}
		dir, err := os.OpenRoot(root)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		remaining := MaxTextBytes - len(prompt)
		seen := map[string]bool{}
		for _, name := range paths {
			if !validPath(name) || seen[name] {
				return nil, fmt.Errorf("invalid or duplicate bundle path %q", name)
			}
			seen[name] = true
			if remaining < 0 {
				return nil, fmt.Errorf("bundle exceeds %d text bytes", MaxTextBytes)
			}
			info, err := dir.Stat(name)
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("%q is not a regular file", name)
			}
			file, err := dir.Open(name)
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(file, int64(remaining)+1))
			file.Close()
			if err != nil {
				return nil, err
			}
			if len(data) > remaining || !utf8.Valid(data) {
				return nil, fmt.Errorf("%q exceeds remaining bundle capacity or is not UTF-8", name)
			}
			remaining -= len(data)
			parts = append(parts, protocol.NewFilePartWithBytes(name, "text/plain", base64.StdEncoding.EncodeToString(data)))
		}
	}
	if len(paths) > 0 || len(metadata) > 0 {
		manifest, err := json.Marshal(struct {
			Files    []string          `json:"files,omitempty"`
			Metadata map[string]string `json:"metadata,omitempty"`
		}{paths, metadata})
		if err != nil {
			return nil, err
		}
		parts = append([]protocol.Part{parts[0], protocol.NewTextPart("Project manifest: " + string(manifest))}, parts[1:]...)
	}
	if _, err := Text(parts); err != nil {
		return nil, err
	}
	return parts, nil
}

func validPath(name string) bool {
	return name != "." && fs.ValidPath(name) && len(name) <= 512 && !strings.ContainsAny(name, "\\\n\r\x00")
}

// Text renders attachments as labeled source for a text model without writing files.
func Text(parts []protocol.Part) (string, error) {
	var text strings.Builder
	files := map[string]bool{}
	for _, part := range parts {
		var content string
		switch p := part.(type) {
		case protocol.TextPart:
			content = p.Text
		case *protocol.TextPart:
			content = p.Text
		case protocol.FilePart:
			var err error
			content, err = fileText(p, files)
			if err != nil {
				return "", err
			}
		case *protocol.FilePart:
			var err error
			content, err = fileText(*p, files)
			if err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("expected text or inline UTF-8 file parts")
		}
		if text.Len() > 0 {
			text.WriteString("\n\n")
		}
		if text.Len()+len(content) > MaxTextBytes {
			return "", fmt.Errorf("bundle exceeds %d text bytes", MaxTextBytes)
		}
		text.WriteString(content)
	}
	return text.String(), nil
}

func fileText(part protocol.FilePart, seen map[string]bool) (string, error) {
	file, ok := part.File.(*protocol.FileWithBytes)
	if !ok || file.Name == nil || !validPath(*file.Name) || seen[*file.Name] || len(seen) >= MaxFiles {
		return "", fmt.Errorf("expected a uniquely named inline file with a relative path")
	}
	name := *file.Name
	if len(file.Bytes) > base64.StdEncoding.EncodedLen(MaxTextBytes) {
		return "", fmt.Errorf("attachment %q is too large", name)
	}
	data, err := base64.StdEncoding.DecodeString(file.Bytes)
	if err != nil || !utf8.Valid(data) {
		return "", fmt.Errorf("attachment %q must be base64-encoded UTF-8", name)
	}
	seen[name] = true
	return fmt.Sprintf("File %q (%d bytes):\n%s", name, len(data), data), nil
}
