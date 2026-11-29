package agentupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestUpdateClaudeInstallsLatestReleaseWithManifestChecksum(t *testing.T) {
	platform, err := claudePlatform()
	if err != nil {
		t.Fatal(err)
	}
	binary := shellBinary(t, "claude 2.1.185")
	sum := sha256.Sum256(binary)
	var requested []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintln(w, "2.1.185")
		case "/2.1.185/manifest.json":
			fmt.Fprintf(w, `{"platforms":{%q:{"checksum":%q}}}`, platform, hex.EncodeToString(sum[:]))
		case "/2.1.185/" + platform + "/claude":
			w.Write(binary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	legacyPath := filepath.Join(t.TempDir(), ".local", "bin", "claude")
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte("legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	installPath := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink(legacyPath, installPath); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	result, err := Update(context.Background(), Options{
		Agent:       AgentClaude,
		InstallPath: installPath,
		HTTPClient:  server.Client(),
		ReleaseBase: server.URL,
		Stdout:      &stdout,
	})
	if err != nil {
		t.Fatalf("update claude: %v", err)
	}

	if result.Agent != AgentClaude || result.Version != "2.1.185" || result.Path != installPath {
		t.Fatalf("result = %#v", result)
	}
	if got, want := stdout.String(), "claude: updated to 2.1.185\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	assertRequests(t, requested, []string{"/latest", "/2.1.185/manifest.json", "/2.1.185/" + platform + "/claude"})
	assertExecutableOutput(t, installPath, "claude 2.1.185\n")
	if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy claude target still exists: %v", err)
	}
}

func TestUpdateClaudeRejectsChecksumMismatchWithoutInstalling(t *testing.T) {
	platform, err := claudePlatform()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0.0/manifest.json":
			fmt.Fprintf(w, `{"platforms":{%q:{"checksum":%q}}}`, platform, strings.Repeat("0", sha256.Size*2))
		case "/1.0.0/" + platform + "/claude":
			w.Write(shellBinary(t, "unexpected claude"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	installPath := filepath.Join(t.TempDir(), "claude")
	_, err = Update(context.Background(), Options{
		Agent:       AgentClaude,
		Version:     "1.0.0",
		InstallPath: installPath,
		HTTPClient:  server.Client(),
		ReleaseBase: server.URL,
	})
	if err == nil || !strings.Contains(err.Error(), "verify claude checksum") {
		t.Fatalf("update err = %v, want checksum error", err)
	}
	if _, statErr := os.Stat(installPath); !os.IsNotExist(statErr) {
		t.Fatalf("install path exists after failed checksum: %v", statErr)
	}
}

func TestUpdateCodexInstallsLatestGitHubReleaseAsset(t *testing.T) {
	assetArch, err := codexAssetArch()
	if err != nil {
		t.Fatal(err)
	}
	assetName := "codex-package-" + assetArch + ".tar.gz"
	archive := codexPackageArchive(t, []codexPackageFile{
		{name: "bin/codex", mode: 0o755, body: shellBinary(t, "codex rust-v0.140.0")},
		{name: "bin/codex-code-mode-host", mode: 0o755, body: shellBinary(t, "code mode host")},
		{name: "codex-package.json", mode: 0o644, body: []byte(`{"version":"0.140.0"}`)},
		{name: "codex-path/rg", mode: 0o755, body: shellBinary(t, "ripgrep")},
		{name: "codex-resources/bwrap", mode: 0o755, body: shellBinary(t, "bwrap")},
		{name: "codex-resources/zsh/codex.zsh", mode: 0o644, body: []byte("#compdef codex\n")},
	})
	var requested []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		switch r.URL.Path {
		case "/latest":
			fmt.Fprint(w, `{"tag_name":"rust-v0.140.0"}`)
		case "/rust-v0.140.0/codex-package_SHA256SUMS":
			fmt.Fprint(w, codexSHA256Sums(assetName, archive))
		case "/rust-v0.140.0/" + assetName:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// EvalSymlinks so the tree matches what the test later resolves the
	// installed binary to: on macOS $TMPDIR lives under /var, itself a
	// symlink to /private/var.
	installRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	installPath := filepath.Join(installRoot, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(installPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installPath, shellBinary(t, "flattened codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	result, err := Update(context.Background(), Options{
		Agent:       AgentCodex,
		InstallPath: installPath,
		HTTPClient:  server.Client(),
		LatestURL:   server.URL + "/latest",
		ReleaseBase: server.URL,
		Stdout:      &stdout,
	})
	if err != nil {
		t.Fatalf("update codex: %v", err)
	}

	if result.Agent != AgentCodex || result.Version != "rust-v0.140.0" || result.Path != installPath {
		t.Fatalf("result = %#v", result)
	}
	if got, want := stdout.String(), "codex: updated to rust-v0.140.0\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	assertRequests(t, requested, []string{"/latest", "/rust-v0.140.0/codex-package_SHA256SUMS", "/rust-v0.140.0/" + assetName})
	assertSymlinkExecutableOutput(t, installPath, "codex rust-v0.140.0\n")

	packageBinary, err := filepath.EvalSymlinks(installPath)
	if err != nil {
		t.Fatalf("resolve installed codex: %v", err)
	}
	packageRoot := filepath.Dir(filepath.Dir(packageBinary))
	wantReleaseRoot := filepath.Join(installRoot, "lib", "codex", "releases") + string(os.PathSeparator)
	if !strings.HasPrefix(packageRoot+string(os.PathSeparator), wantReleaseRoot) {
		t.Fatalf("package root = %q, want under %q", packageRoot, wantReleaseRoot)
	}
	rootInfo, err := os.Stat(packageRoot)
	if err != nil {
		t.Fatalf("stat package root: %v", err)
	}
	if perm := rootInfo.Mode().Perm(); perm != 0o755 {
		t.Fatalf("package root perm = %o, want 0755 (world-traversable)", perm)
	}
	helperLink := filepath.Join(installRoot, "bin", "codex-code-mode-host")
	assertSymlinkExecutableOutput(t, helperLink, "code mode host\n")
	helperTarget, err := filepath.EvalSymlinks(helperLink)
	if err != nil {
		t.Fatalf("resolve code mode host symlink: %v", err)
	}
	if want := filepath.Join(packageRoot, "bin", "codex-code-mode-host"); helperTarget != want {
		t.Fatalf("code mode host target = %q, want %q", helperTarget, want)
	}
	assertExecutableOutput(t, filepath.Join(packageRoot, "bin", "codex-code-mode-host"), "code mode host\n")
	assertExecutableOutput(t, filepath.Join(packageRoot, "codex-path", "rg"), "ripgrep\n")
	assertExecutableOutput(t, filepath.Join(packageRoot, "codex-resources", "bwrap"), "bwrap\n")
	assertFileContents(t, filepath.Join(packageRoot, "codex-package.json"), `{"version":"0.140.0"}`)
	assertFileContents(t, filepath.Join(packageRoot, "codex-resources", "zsh", "codex.zsh"), "#compdef codex\n")
}

func TestUpdateCodexRetainsPreviousVersionedPackage(t *testing.T) {
	assetArch, err := codexAssetArch()
	if err != nil {
		t.Fatal(err)
	}
	assetName := "codex-package-" + assetArch + ".tar.gz"
	archives := map[string][]byte{
		"rust-v0.140.0": codexPackageArchive(t, []codexPackageFile{
			{name: "bin/codex", mode: 0o755, body: shellBinary(t, "codex 0.140.0")},
			{name: "bin/codex-code-mode-host", mode: 0o755, body: shellBinary(t, "host 0.140.0")},
		}),
		"rust-v0.141.0": codexPackageArchive(t, []codexPackageFile{
			{name: "bin/codex", mode: 0o755, body: shellBinary(t, "codex 0.141.0")},
			{name: "bin/codex-code-mode-host", mode: 0o755, body: shellBinary(t, "host 0.141.0")},
		}),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for tag, archive := range archives {
			switch r.URL.Path {
			case "/" + tag + "/codex-package_SHA256SUMS":
				fmt.Fprint(w, codexSHA256Sums(assetName, archive))
				return
			case "/" + tag + "/" + assetName:
				w.Write(archive)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	installPath := filepath.Join(t.TempDir(), "bin", "codex")
	var firstPackageBinary string
	for _, tag := range []string{"rust-v0.140.0", "rust-v0.141.0"} {
		_, err := Update(context.Background(), Options{
			Agent:       AgentCodex,
			Version:     tag,
			InstallPath: installPath,
			HTTPClient:  server.Client(),
			ReleaseBase: server.URL,
		})
		if err != nil {
			t.Fatalf("update codex to %s: %v", tag, err)
		}
		if tag == "rust-v0.140.0" {
			firstPackageBinary, err = filepath.EvalSymlinks(installPath)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	assertSymlinkExecutableOutput(t, installPath, "codex 0.141.0\n")
	assertExecutableOutput(t, firstPackageBinary, "codex 0.140.0\n")
	// The upgrade retargets the code mode host symlink to the new package
	// while the prior package (still referenced by running processes) stays.
	helperLink := filepath.Join(filepath.Dir(installPath), "codex-code-mode-host")
	assertSymlinkExecutableOutput(t, helperLink, "host 0.141.0\n")
	assertExecutableOutput(t, filepath.Join(filepath.Dir(firstPackageBinary), "codex-code-mode-host"), "host 0.140.0\n")
}

func TestResolveCodexTagUsesGitHubLatestRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.Redirect(w, r, "/openai/codex/releases/tag/rust-v0.141.0", http.StatusFound)
		case "/openai/codex/releases/tag/rust-v0.141.0":
			fmt.Fprint(w, "<html>release page</html>")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	tag, err := resolveCodexTag(context.Background(), newUpdater(server.Client(), nil), server.URL+"/latest", "")
	if err != nil {
		t.Fatalf("resolve codex tag: %v", err)
	}
	if tag != "rust-v0.141.0" {
		t.Fatalf("tag = %q, want rust-v0.141.0", tag)
	}
}

func TestUpdateCodexVersionOverrideSkipsLatestLookupAndNormalizesTag(t *testing.T) {
	assetArch, err := codexAssetArch()
	if err != nil {
		t.Fatal(err)
	}
	assetName := "codex-package-" + assetArch + ".tar.gz"
	archive := codexArchive(t, "bin/codex", shellBinary(t, "codex"))
	var requested []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		switch r.URL.Path {
		case "/rust-v0.140.0/codex-package_SHA256SUMS":
			fmt.Fprint(w, codexSHA256Sums(assetName, archive))
		case "/rust-v0.140.0/" + assetName:
			w.Write(archive)
		default:
			http.NotFound(w, r)
			return
		}
	}))
	defer server.Close()

	result, err := Update(context.Background(), Options{
		Agent:       AgentCodex,
		Version:     "0.140.0",
		InstallPath: filepath.Join(t.TempDir(), "codex"),
		HTTPClient:  server.Client(),
		LatestURL:   server.URL + "/latest",
		ReleaseBase: server.URL,
	})
	if err != nil {
		t.Fatalf("update codex: %v", err)
	}
	if result.Version != "rust-v0.140.0" {
		t.Fatalf("version = %q, want rust-v0.140.0", result.Version)
	}
	assertRequests(t, requested, []string{"/rust-v0.140.0/codex-package_SHA256SUMS", "/rust-v0.140.0/" + assetName})
}

func TestUpdateCodexRejectsArchiveWithoutPlatformBinary(t *testing.T) {
	assetArch, err := codexAssetArch()
	if err != nil {
		t.Fatal(err)
	}
	assetName := "codex-package-" + assetArch + ".tar.gz"
	archive := codexArchive(t, "codex-other-platform", shellBinary(t, "codex"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rust-v0.140.0/codex-package_SHA256SUMS":
			fmt.Fprint(w, codexSHA256Sums(assetName, archive))
		case "/rust-v0.140.0/" + assetName:
			w.Write(archive)
		default:
			http.NotFound(w, r)
			return
		}
	}))
	defer server.Close()

	installPath := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(installPath, shellBinary(t, "existing codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = Update(context.Background(), Options{
		Agent:       AgentCodex,
		Version:     "rust-v0.140.0",
		InstallPath: installPath,
		HTTPClient:  server.Client(),
		ReleaseBase: server.URL,
	})
	if err == nil || !strings.Contains(err.Error(), "codex archive missing") {
		t.Fatalf("update err = %v, want missing binary error", err)
	}
	assertExecutableOutput(t, installPath, "existing codex\n")
}

func TestUpdateCodexRejectsArchiveChecksumMismatch(t *testing.T) {
	assetArch, err := codexAssetArch()
	if err != nil {
		t.Fatal(err)
	}
	assetName := "codex-package-" + assetArch + ".tar.gz"
	archive := codexArchive(t, "bin/codex", shellBinary(t, "codex"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rust-v0.140.0/codex-package_SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", sha256.Size*2), assetName)
		case "/rust-v0.140.0/" + assetName:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	installPath := filepath.Join(t.TempDir(), "codex")
	_, err = Update(context.Background(), Options{
		Agent:       AgentCodex,
		Version:     "rust-v0.140.0",
		InstallPath: installPath,
		HTTPClient:  server.Client(),
		ReleaseBase: server.URL,
	})
	if err == nil || !strings.Contains(err.Error(), "verify codex archive checksum") {
		t.Fatalf("update err = %v, want checksum error", err)
	}
	if _, statErr := os.Stat(installPath); !os.IsNotExist(statErr) {
		t.Fatalf("install path exists after failed archive checksum: %v", statErr)
	}
}

func TestUpdateRejectsUnsupportedAgent(t *testing.T) {
	_, err := Update(context.Background(), Options{Agent: "other"})
	if err == nil || !strings.Contains(err.Error(), "unsupported agent updater") {
		t.Fatalf("update err = %v, want unsupported agent error", err)
	}
}

func shellBinary(t *testing.T, output string) []byte {
	t.Helper()
	return []byte("#!/bin/sh\nprintf '%s\\n' " + shellQuote(output) + "\n")
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func codexArchive(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	return codexPackageArchive(t, []codexPackageFile{{name: name, mode: 0o755, body: body}})
}

type codexPackageFile struct {
	name string
	mode int64
	body []byte
}

func codexPackageArchive(t *testing.T, files []codexPackageFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for _, file := range files {
		header := &tar.Header{
			Name: file.name,
			Mode: file.mode,
			Size: int64(len(file.body)),
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatalf("write codex tar header: %v", err)
		}
		if _, err := tw.Write(file.body); err != nil {
			t.Fatalf("write codex tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func codexSHA256Sums(assetName string, archive []byte) string {
	sum := sha256.Sum256(archive)
	return fmt.Sprintf("%x  %s\n", sum, assetName)
}

func assertRequests(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}

func assertExecutableOutput(t *testing.T, path, want string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat installed executable: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("installed executable is still a symlink")
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("installed executable is not executable: %v", info.Mode())
	}
	out, err := exec.Command(path).Output()
	if err != nil {
		t.Fatalf("run installed executable: %v", err)
	}
	if string(out) != want {
		t.Fatalf("executable output = %q, want %q", string(out), want)
	}
}

func assertSymlinkExecutableOutput(t *testing.T, path, want string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat installed executable symlink: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("installed executable is not a symlink: %v", info.Mode())
	}
	out, err := exec.Command(path).Output()
	if err != nil {
		t.Fatalf("run installed executable symlink: %v", err)
	}
	if string(out) != want {
		t.Fatalf("executable output = %q, want %q", string(out), want)
	}
}

func assertFileContents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s contents = %q, want %q", path, got, want)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUpdateOpenCodeRetriesTransientHTTPErrors(t *testing.T) {
	pkgName, err := openCodePackageName(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	binary := shellBinary(t, "opencode 2.2.0")
	archive := openCodeArchive(t, openCodeArchiveBinary, tar.TypeReg, binary)
	wantIntegrity := integrity(archive)

	var metaAttempts, tarballAttempts atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + pkgName + "/latest":
			switch metaAttempts.Add(1) {
			case 1:
				http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
			case 2:
				http.Error(w, "rate limited", http.StatusTooManyRequests)
			default:
				fmt.Fprintf(w, `{"version":"2.2.0","dist":{"tarball":"%s/tarball.tgz","integrity":%q}}`, server.URL, wantIntegrity)
			}
		case "/tarball.tgz":
			if tarballAttempts.Add(1) == 1 {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	installPath := filepath.Join(t.TempDir(), "opencode")
	configDir := filepath.Join(t.TempDir(), "etc-opencode")
	res, err := Update(context.Background(), Options{
		Agent:                AgentOpenCode,
		InstallPath:          installPath,
		HTTPClient:           server.Client(),
		ReleaseBase:          server.URL,
		OpenCodeConfigDir:    configDir,
		OpenCodeLegacyPlugin: filepath.Join(t.TempDir(), "legacy.js"),
	})
	if err != nil {
		t.Fatalf("Update(opencode) with transient errors: %v", err)
	}
	if res.Version != "2.2.0" {
		t.Fatalf("version = %q, want 2.2.0", res.Version)
	}
	if got := metaAttempts.Load(); got != 3 {
		t.Errorf("metadata attempts = %d, want 3", got)
	}
	if got := tarballAttempts.Load(); got != 2 {
		t.Errorf("tarball attempts = %d, want 2", got)
	}
	assertExecutableOutput(t, installPath, "opencode 2.2.0\n")
}

func TestUpdaterGetRetryPolicy(t *testing.T) {
	t.Run("retries transport error until success", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			u := newUpdater(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				if attempts < 4 {
					return nil, io.ErrUnexpectedEOF
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("ok")),
					Request:    r,
				}, nil
			})}, nil)
			text, err := u.readText(t.Context(), "https://example.test/latest", "fetch")
			if err != nil {
				t.Fatalf("readText = %v, want success on attempt 4", err)
			}
			if text != "ok" || attempts != 4 {
				t.Fatalf("got (%q, %d attempts), want (\"ok\", 4)", text, attempts)
			}
		})
	})

	t.Run("does not retry 404 or block on stalled body", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			pr, pw := io.Pipe()
			defer pw.Close()
			u := newUpdater(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       pr,
					Request:    r,
				}, nil
			})}, nil)
			_, err := u.get(t.Context(), "https://example.test/missing", "fetch")
			if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
				t.Fatalf("err = %v, want HTTP 404", err)
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1", attempts)
			}
		})
	})

	t.Run("exhausts retries on 503", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			u := newUpdater(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Body:       io.NopCloser(strings.NewReader("busy")),
					Request:    r,
				}, nil
			})}, nil)
			_, err := u.get(t.Context(), "https://example.test/busy", "fetch")
			if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
				t.Fatalf("err = %v, want HTTP 503", err)
			}
			if attempts != 4 {
				t.Fatalf("attempts = %d, want 4", attempts)
			}
		})
	})

	t.Run("stops retrying when context expires during backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
			defer cancel()
			var attempts int
			u := newUpdater(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Body:       io.NopCloser(strings.NewReader("bad gateway")),
					Request:    r,
				}, nil
			})}, nil)
			_, err := u.get(ctx, "https://example.test/gw", "fetch")
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v, want context.DeadlineExceeded", err)
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1", attempts)
			}
		})
	})
}
