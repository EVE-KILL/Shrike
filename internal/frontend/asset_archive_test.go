package frontend

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sync/errgroup"
)

func TestAssetArchiveSurvivesRollout(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	const revision = "1234567890abcdef"
	const oldJS = "import '/assets/1234567890abcdef/chunks/old.js';"
	manifest := assetManifest{revision: revision, files: map[string]asset{
		"site.js":       {data: []byte(oldJS)},
		"chunks/old.js": {data: []byte("export default 1;")},
	}}
	// The old replica is already serving when two new replicas export their
	// own revision. All three share only the persistent directory.
	handler := New(Options{AssetArchive: &AssetArchive{root: root}})
	var publishers errgroup.Group
	for range 2 {
		publishers.Go(func() error { return publishAssetRevision(root, manifest) })
	}
	if err := publishers.Wait(); err != nil {
		t.Fatal(err)
	}
	req := func(method, name string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/assets/"+name, nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	target := revision + "/site.js"
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(oldJS)))
	get := req("GET", target, nil)
	if get.Code != 200 || get.Body.String() != oldJS || get.Header().Get("ETag") != tag ||
		!strings.Contains(get.Header().Get("Cache-Control"), "immutable") ||
		!strings.Contains(get.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("archived JS: %d %v %q", get.Code, get.Header(), get.Body)
	}
	if head := req("HEAD", target, nil); head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != fmt.Sprint(len(oldJS)) {
		t.Fatalf("HEAD: %d %v %q", head.Code, head.Header(), head.Body)
	}
	if match := req("GET", target, map[string]string{"If-None-Match": tag}); match.Code != 304 || match.Body.Len() != 0 {
		t.Fatalf("conditional GET: %d %q", match.Code, match.Body)
	}
	if part := req("GET", target, map[string]string{"Range": "bytes=0-5"}); part.Code != 206 || part.Body.String() != "import" {
		t.Fatalf("partial GET: %d %q", part.Code, part.Body)
	}
	if child := req("GET", revision+"/chunks/old.js", nil); child.Code != 200 || child.Body.String() != "export default 1;" {
		t.Fatalf("archived dependency: %d %q", child.Code, child.Body)
	}
	// A stored symlink can never expose files outside the archive.
	external := filepath.Join(t.TempDir(), "secret.js")
	if err := os.WriteFile(external, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(external, revision+"/escape.js"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0000000000000000/site.js", revision + "/missing.js", revision + "/escape.js", revision + "/chunks/", revision + "/site.js/child"} {
		if w := req("GET", name, nil); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(entries) != 1 || entries[0].Name() != revision {
		t.Fatalf("published directories: %v, %v", entries, err)
	}
}

func TestOpenAssetArchivePublishesEmbeddedRevision(t *testing.T) {
	dir := t.TempDir()
	a, err := OpenAssetArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	current := loadAssets()
	for _, name := range []string{"site.js", "icons.svg"} {
		data, err := a.root.ReadFile(current.revision + "/" + name)
		if err != nil || string(data) != string(current.files[name].data) {
			t.Fatalf("published %s differs from its embedded revision: %v", name, err)
		}
	}
}
