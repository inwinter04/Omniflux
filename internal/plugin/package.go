package plugin

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const PluginPackageExtension = ".ofp"

func ParsePackage(data []byte, filename string) (Manifest, error) {
	if !strings.EqualFold(filepath.Ext(filename), PluginPackageExtension) {
		return Manifest{}, fmt.Errorf("plugin package %q: extension must be .ofp", filename)
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Manifest{}, fmt.Errorf("open plugin package: %w", err)
	}
	manifestData, err := readZipManifest(reader)
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(manifestData)
}

func ExtractPackage(data []byte, dest string) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("open plugin package: %w", err)
	}
	for _, file := range reader.File {
		target, err := safeJoin(dest, file.Name)
		if err != nil {
			return "", err
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", fmt.Errorf("create plugin directory: %w", err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", fmt.Errorf("create plugin directory: %w", err)
		}
		rc, err := file.Open()
		if err != nil {
			return "", fmt.Errorf("open plugin file %q: %w", file.Name, err)
		}
		err = writeFile(target, rc, file.Mode().Perm())
		rc.Close()
		if err != nil {
			return "", err
		}
	}
	return "", nil
}

func PackageHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readZipManifest(reader *zip.Reader) ([]byte, error) {
	for _, file := range reader.File {
		name := path.Clean(file.Name)
		if name != "plugin.json" && name != "plugin.yaml" && name != "plugin.yml" {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open plugin manifest: %w", err)
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	return nil, fmt.Errorf("plugin package does not contain plugin.json, plugin.yaml or plugin.yml")
}

func safeJoin(base, name string) (string, error) {
	clean := path.Clean("/" + name)
	target := filepath.Join(base, filepath.FromSlash(clean))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("plugin package path %q escapes destination", name)
	}
	return target, nil
}

func writeFile(target string, reader io.Reader, mode os.FileMode) error {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("create plugin file %q: %w", target, err)
	}
	defer file.Close()
	if _, err := io.Copy(file, reader); err != nil {
		return fmt.Errorf("write plugin file %q: %w", target, err)
	}
	return nil
}
