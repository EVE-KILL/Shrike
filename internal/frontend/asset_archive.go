package frontend

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var assetRevision = regexp.MustCompile("^[0-9a-f]{16}$")

// AssetArchive holds immutable frontend revisions shared by the serving replicas.
type AssetArchive struct {
	root *os.Root
	// A stored revision never changes. Only successful reads of real files add keys.
	etags sync.Map
}

// OpenAssetArchive publishes this build's complete rendered asset tree before
// the replica serves HTML. An empty directory setting disables the archive.
func OpenAssetArchive(directory string) (*AssetArchive, error) {
	if directory == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	if err := publishAssetRevision(root, loadAssets()); err != nil {
		_ = root.Close()
		return nil, err
	}
	return &AssetArchive{root: root}, nil
}

func (a *AssetArchive) Close() error { return a.root.Close() }

func publishAssetRevision(root *os.Root, manifest assetManifest) error {
	info, err := root.Stat(manifest.revision)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("asset revision %s is not a directory", manifest.revision)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	temp, err := os.MkdirTemp(root.Name(), ".publish-")
	if err != nil {
		return err
	}
	staging := filepath.Base(temp)
	defer func() { _ = root.RemoveAll(staging) }()
	for name, file := range manifest.files {
		dest := filepath.Join(staging, filepath.FromSlash(name))
		if err := root.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
			return err
		}
		if err := root.WriteFile(dest, file.data, 0o600); err != nil {
			return err
		}
	}
	// Readers only see complete directories. A second publisher of this
	// content-addressed revision may have finished while we wrote our copy.
	if err := root.Rename(staging, manifest.revision); err != nil {
		if info, statErr := root.Stat(manifest.revision); statErr == nil && info.IsDir() {
			return nil
		}
		return err
	}
	return nil
}

// serve returns false for unknown revisions and paths, allowing the ordinary
// asset handler to produce its cache policy for missing files.
func (a *AssetArchive) serve(w http.ResponseWriter, r *http.Request, name string) bool {
	revision, fileName, ok := strings.Cut(name, "/")
	if a == nil || !ok || !assetRevision.MatchString(revision) || !fs.ValidPath(fileName) || fileName == "." {
		return false
	}
	file, err := a.root.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	tag, err := a.fileETag(name, file)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Asset unavailable", http.StatusInternalServerError)
		return true
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", tag)
	if contentType := mime.TypeByExtension(path.Ext(fileName)); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	http.ServeContent(w, r, path.Base(fileName), time.Time{}, file)
	return true
}

func (a *AssetArchive) fileETag(name string, file *os.File) (string, error) {
	if entry, ok := a.etags.Load(name); ok {
		return entry.(string), nil
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	tag := fmt.Sprintf(`"%x"`, hash.Sum(nil))
	a.etags.Store(name, tag)
	return tag, nil
}
