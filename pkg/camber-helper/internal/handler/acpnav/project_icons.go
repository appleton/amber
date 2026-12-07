package acpnav

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/tliron/glsp"
)

const (
	maxIconFileBytes    = 2 << 20
	maxIconDataBytes    = 64 << 10
	maxSuggestedIcons   = 12
	maxDiscoveryEntries = 100_000
)

func (s *Server) ListProjectIcons(ctx context.Context, req *methods.ACPNavListProjectIconsParams, _ *glsp.Context) (methods.ACPNavProjectIconsState, error) {
	project, err := s.iconProjectPath(ctx, req.Path)
	if err != nil {
		return methods.ACPNavProjectIconsState{}, err
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return methods.ACPNavProjectIconsState{}, fmt.Errorf("opening project folder: %w", err)
	}
	defer root.Close()

	icons, err := discoverProjectIcons(ctx, root)
	return methods.ACPNavProjectIconsState{Icons: icons}, err
}

func (s *Server) SetProjectIcon(ctx context.Context, req *methods.ACPNavSetProjectIconParams, gCtx *glsp.Context) (methods.ACPNavProjectIconState, error) {
	project, err := s.iconProjectPath(ctx, req.Path)
	if err != nil {
		return methods.ACPNavProjectIconState{}, err
	}
	var icon methods.ACPNavProjectIcon
	if req.IconData != nil {
		icon, err = decodeUploadedProjectIcon(req.IconPath, *req.IconData)
		if err != nil {
			return methods.ACPNavProjectIconState{}, err
		}
	} else if req.IconPath != "" {
		root, err := os.OpenRoot(project)
		if err != nil {
			return methods.ACPNavProjectIconState{}, fmt.Errorf("opening project folder: %w", err)
		}
		defer root.Close()
		icon, err = readProjectIcon(root, req.IconPath)
		if err != nil {
			return methods.ACPNavProjectIconState{}, err
		}
	}
	state := methods.ACPNavProjectIconState{}
	err = s.store.db.QueryRowContext(ctx, `
UPDATE projects SET icon_path = ?, icon_data_url = ?, icon_revision = MAX(icon_revision + 1, ?)
WHERE path = ? AND is_worktree = 0
RETURNING icon_revision
`, icon.Path, icon.DataURL, time.Now().UnixMicro(), project).Scan(&state.IconRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return methods.ACPNavProjectIconState{}, fmt.Errorf("project not found: %s", project)
	}
	if err != nil {
		return methods.ACPNavProjectIconState{}, fmt.Errorf("saving project icon: %w", err)
	}
	if icon.Path != "" {
		state.Icon = &icon
	}
	s.NotifyDidChange(ctx, gCtx)
	return state, nil
}

func (s *Server) iconProjectPath(ctx context.Context, project string) (string, error) {
	if s.store == nil {
		return "", sql.ErrConnDone
	}
	project = cleanPath(project)
	if !filepath.IsAbs(project) {
		return "", errors.New("an absolute project folder is required")
	}
	var registered string
	err := s.store.db.QueryRowContext(ctx, "SELECT path FROM projects WHERE path = ? AND is_worktree = 0", project).Scan(&registered)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("project not found: %s", project)
	}
	return registered, err
}

func discoverProjectIcons(ctx context.Context, root *os.Root) ([]methods.ACPNavProjectIcon, error) {
	type candidate struct {
		path string
		rank int
	}
	var matches []candidate
	visited := 0
	err := fs.WalkDir(root.FS(), ".", func(relative string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		visited++
		if visited > maxDiscoveryEntries {
			return fs.SkipAll
		}
		if err != nil {
			if relative == "." {
				return err
			}
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".next", ".turbo", "node_modules", "dist", "build", "target", "vendor", "third_party":
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() && isProjectImage(entry.Name()) {
			if rank := projectIconRank(relative); rank > 0 {
				matches = append(matches, candidate{path: relative, rank: rank})
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("searching for project icons: %w", err)
	}
	slices.SortFunc(matches, func(a, b candidate) int {
		if a.rank != b.rank {
			return b.rank - a.rank
		}
		return strings.Compare(a.path, b.path)
	})

	var icons []methods.ACPNavProjectIcon
	for _, match := range matches[:min(len(matches), maxSuggestedIcons*8)] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		icon, err := readProjectIcon(root, match.path)
		if err == nil {
			icons = append(icons, icon)
			if len(icons) == maxSuggestedIcons {
				break
			}
		}
	}
	return icons, nil
}

func projectIconRank(relative string) int {
	lower := strings.ToLower(relative)
	name := strings.TrimSuffix(path.Base(lower), path.Ext(lower))
	depth := min(strings.Count(lower, "/"), 20)
	if path.Base(path.Dir(lower)) == "appicon.appiconset" {
		return 90 - depth
	}
	switch {
	case name == "favicon", name == "app-icon", name == "appicon", name == "apple-touch-icon":
		return 100 - depth
	case name == "icon":
		return 95 - depth
	case name == "logo", strings.HasSuffix(name, "-logo"), strings.HasSuffix(name, "_logo"):
		return 85 - depth
	case strings.HasPrefix(name, "favicon-"), name == "icon-192", name == "icon-512":
		return 80 - depth
	default:
		return 0
	}
}

func isProjectImage(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".svg", ".ico", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

func decodeUploadedProjectIcon(relative, encoded string) (methods.ACPNavProjectIcon, error) {
	if !fs.ValidPath(relative) || !isProjectImage(relative) {
		return methods.ACPNavProjectIcon{}, errors.New("choose a supported image file")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(maxIconFileBytes) {
		return methods.ACPNavProjectIcon{}, errors.New("choose an icon smaller than 2 MB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return methods.ACPNavProjectIcon{}, errors.New("invalid project icon data")
	}
	return projectIconFromBytes(relative, data)
}

func readProjectIcon(root *os.Root, relative string) (methods.ACPNavProjectIcon, error) {
	if !fs.ValidPath(relative) || !isProjectImage(relative) {
		return methods.ACPNavProjectIcon{}, errors.New("choose an image file inside the project")
	}
	// OpenRoot keeps resolution inside the project, including when a file or a
	// parent directory is replaced with a symlink between browsing and saving.
	file, err := root.OpenFile(relative, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return methods.ACPNavProjectIcon{}, fmt.Errorf("opening project icon: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return methods.ACPNavProjectIcon{}, err
	}
	if !info.Mode().IsRegular() {
		return methods.ACPNavProjectIcon{}, errors.New("the icon must be a regular image file")
	}
	if info.Size() > maxIconFileBytes {
		return methods.ACPNavProjectIcon{}, errors.New("choose an icon smaller than 2 MB")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxIconFileBytes+1))
	if err != nil {
		return methods.ACPNavProjectIcon{}, err
	}
	return projectIconFromBytes(relative, data)
}

func projectIconFromBytes(relative string, data []byte) (methods.ACPNavProjectIcon, error) {
	if len(data) > maxIconFileBytes {
		return methods.ACPNavProjectIcon{}, errors.New("choose an icon smaller than 2 MB")
	}

	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif":
		thumbnail, err := projectIconPNG(data)
		if err != nil {
			return methods.ACPNavProjectIcon{}, err
		}
		data = thumbnail
		mime = "image/png"
	case "image/x-icon":
		if len(data) > maxIconDataBytes || !validProjectICO(data) {
			return methods.ACPNavProjectIcon{}, errors.New("choose a valid ICO icon under 64 KB")
		}
	case "image/webp":
		if len(data) > maxIconDataBytes || !validProjectWebP(data) {
			return methods.ACPNavProjectIcon{}, errors.New("choose a valid WebP icon under 64 KB")
		}
	default:
		var svg struct{ XMLName xml.Name }
		if !strings.EqualFold(path.Ext(relative), ".svg") || len(data) > maxIconDataBytes ||
			xml.Unmarshal(data, &svg) != nil || svg.XMLName != (xml.Name{Space: "http://www.w3.org/2000/svg", Local: "svg"}) {
			return methods.ACPNavProjectIcon{}, errors.New("choose a valid PNG, SVG, ICO, JPEG, GIF, or WebP image")
		}
		// SVG is only used as the source of an img element, never embedded as markup.
		mime = "image/svg+xml"
	}
	if len(data) > maxIconDataBytes {
		return methods.ACPNavProjectIcon{}, errors.New("choose a smaller SVG, ICO, or WebP icon")
	}
	return methods.ACPNavProjectIcon{
		Path:    relative,
		DataURL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
	}, nil
}

func projectIconPNG(data []byte) ([]byte, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 2048 || config.Height > 2048 {
		return nil, errors.New("choose a valid image up to 2048 × 2048 pixels")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decoding project icon: %w", err)
	}
	var output bytes.Buffer
	bounds := source.Bounds()
	if longest := max(bounds.Dx(), bounds.Dy()); longest > 64 {
		width := max(1, bounds.Dx()*64/longest)
		height := max(1, bounds.Dy()*64/longest)
		thumbnail := image.NewRGBA(image.Rect(0, 0, width, height))
		for y := range height {
			for x := range width {
				sx := bounds.Min.X + (2*x+1)*bounds.Dx()/(2*width)
				sy := bounds.Min.Y + (2*y+1)*bounds.Dy()/(2*height)
				thumbnail.Set(x, y, source.At(sx, sy))
			}
		}
		source = thumbnail
	}
	if err := png.Encode(&output, source); err != nil {
		return nil, fmt.Errorf("encoding project icon: %w", err)
	}
	return output.Bytes(), nil
}
