package acpproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/mod/semver"
)

const (
	claudeReleases = "https://downloads.claude.ai/claude-code-releases"
	codexReleases  = "https://releases.openai.com/codex"
)

type nativeRelease struct {
	version, url, checksum string
}

func stableVersion(v string) bool {
	return semver.IsValid("v"+v) && semver.Canonical("v"+v) == "v"+v && semver.Prerelease("v"+v) == ""
}

func latestNativeRelease(ctx context.Context, provider, channel string) (nativeRelease, error) {
	var r nativeRelease
	switch provider {
	case "claude":
		if channel != "latest" && channel != "stable" {
			return r, errors.New("invalid Claude Code release channel")
		}
		data, err := releaseMetadata(ctx, claudeReleases+"/"+channel)
		if err != nil {
			return r, err
		}
		r.version = strings.TrimSpace(string(data))
		if !stableVersion(r.version) {
			return r, errors.New("invalid Claude Code release version")
		}
		// The per-platform manifest is only needed on explicit install.
		return r, nil
	case "codex":
		data, err := releaseMetadata(ctx, codexReleases+"/channels/latest")
		if err != nil {
			return r, err
		}
		return codexRelease(data, runtime.GOARCH)
	default:
		return r, errors.New("unsupported native provider")
	}
}

func codexRelease(data []byte, arch string) (nativeRelease, error) {
	var feed struct {
		Tag    string `json:"tag_name"`
		Assets []struct{ Name, Digest string }
	}
	if err := json.Unmarshal(data, &feed); err != nil {
		return nativeRelease{}, err
	}
	v, ok := strings.CutPrefix(feed.Tag, "rust-v")
	if !ok || !stableVersion(v) {
		return nativeRelease{}, errors.New("invalid Codex release version")
	}
	target := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[arch]
	name := "codex-package-" + target + "-apple-darwin.tar.gz"
	for _, asset := range feed.Assets {
		if asset.Name == name && target != "" {
			digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
			if ok && validDigest(digest) {
				return nativeRelease{v, codexReleases + "/releases/" + v + "/" + name, digest}, nil
			}
		}
	}
	return nativeRelease{}, errors.New("no verified Codex package for this Mac")
}

func claudeRelease(data []byte, version, arch string) (nativeRelease, error) {
	var manifest struct {
		Version   string
		Platforms map[string]struct{ Binary, Checksum string }
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nativeRelease{}, err
	}
	platform := map[string]string{"amd64": "darwin-x64", "arm64": "darwin-arm64"}[arch]
	asset := manifest.Platforms[platform]
	if platform == "" || manifest.Version != version || !stableVersion(version) || asset.Binary != "claude" || !validDigest(asset.Checksum) {
		return nativeRelease{}, errors.New("no verified Claude Code package for this Mac")
	}
	return nativeRelease{version, claudeReleases + "/" + version + "/" + platform + "/claude", asset.Checksum}, nil
}

func validDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

func releaseMetadata(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := registryHTTPClient(registryFetchTimeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("checking CLI release: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, registryMetadataMaxBytes+1))
	if len(data) > registryMetadataMaxBytes {
		return nil, errors.New("CLI release metadata too large")
	}
	return data, err
}

func (r nativeRelease) download(ctx context.Context, provider, dir string) error {
	if provider == "codex" {
		if !validDigest(r.checksum) {
			return errors.New("missing Codex checksum")
		}
		// The package includes the code-mode host, exec server and resources.
		return downloadAndExtractRegistryBinary(ctx, r.url, r.checksum, dir)
	}
	data, err := releaseMetadata(ctx, claudeReleases+"/"+r.version+"/manifest.json")
	if err != nil {
		return err
	}
	r, err = claudeRelease(data, r.version, runtime.GOARCH)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return err
	}
	resp, err := registryHTTPClient(registryDownloadTimeout).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading Claude Code: %s", resp.Status)
	}
	if err = os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		return err
	}
	return writeClaude(resp.Body, filepath.Join(dir, "bin", "claude"), r.checksum)
}

func writeClaude(reader io.Reader, path, digest string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(reader, registryArchiveMaxBytes+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n > registryArchiveMaxBytes || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), digest) {
		return errors.New("checksum verification failed for Claude Code")
	}
	return os.Chmod(path, 0700)
}
