package handler

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-backend/internal/store/repo"
)

// setupUpgradeTestEnv prepares a fake systemd panel deployment under dir and
// points the executor at it. It returns the paths the upgrade touches.
func setupUpgradeTestEnv(t *testing.T, dir string) (binaryPath, envPath, webPath string) {
	t.Helper()
	binaryPath = filepath.Join(dir, "bin", "paneld")
	envPath = filepath.Join(dir, ".env")
	webPath = filepath.Join(dir, "web")
	if err := os.MkdirAll(filepath.Dir(binaryPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(bin) error = %v", err)
	}
	if err := os.WriteFile(binaryPath, []byte("OLD-BINARY"), 0o755); err != nil {
		t.Fatalf("WriteFile(binary) error = %v", err)
	}
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test\nFLYX_VERSION=2.1.8\nBACKEND_PORT=6365\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(env) error = %v", err)
	}
	if err := os.MkdirAll(webPath, 0o755); err != nil {
		t.Fatalf("MkdirAll(web) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(webPath, "index.html"), []byte("old"), 0o644); err != nil {
		t.Fatalf("WriteFile(index) error = %v", err)
	}
	return
}

// fakeSystemdEnvironment makes capability() pass without real systemd or root.
func fakeSystemdEnvironment(t *testing.T, dir string) {
	t.Helper()
	t.Setenv(panelDeployDirEnv, dir)
	t.Setenv(panelServiceUnitEnv, "flyx-panel")
	originalRoot := systemUpgradeIsRoot
	systemUpgradeIsRoot = func() bool { return true }
	t.Cleanup(func() { systemUpgradeIsRoot = originalRoot })
	originalCommandOK := systemUpgradeCommandOK
	systemUpgradeCommandOK = func(ctx context.Context, name string, args ...string) error { return nil }
	t.Cleanup(func() { systemUpgradeCommandOK = originalCommandOK })
}

func TestCapabilityPassesForSystemdDeployment(t *testing.T) {
	dir := t.TempDir()
	setupUpgradeTestEnv(t, dir)
	fakeSystemdEnvironment(t, dir)

	exec := newSystemUpgradeExecutor()
	capability := exec.capability(t.Context())
	if !capability.Capable {
		t.Fatalf("capability.Capable = false, reasons = %v", capability.Reasons)
	}
	if capability.DeployDir != dir {
		t.Fatalf("capability.DeployDir = %q, want %q", capability.DeployDir, dir)
	}
	if capability.ServiceUnit != "flyx-panel" {
		t.Fatalf("capability.ServiceUnit = %q, want flyx-panel", capability.ServiceUnit)
	}
}

func TestCapabilityFailsWithoutSystemdDeployment(t *testing.T) {
	t.Setenv(panelDeployDirEnv, t.TempDir())
	t.Setenv(panelServiceUnitEnv, "flyx-panel")
	// No bin/paneld, no .env, no web, not root: every probe must fail.
	originalRoot := systemUpgradeIsRoot
	systemUpgradeIsRoot = func() bool { return false }
	t.Cleanup(func() { systemUpgradeIsRoot = originalRoot })
	exec := newSystemUpgradeExecutor()
	capability := exec.capability(t.Context())
	if capability.Capable {
		t.Fatal("capability.Capable = true, want false")
	}
	if len(capability.Reasons) < 3 {
		t.Fatalf("expected several reasons, got %v", capability.Reasons)
	}
	joined := strings.Join(capability.Reasons, "; ")
	for _, want := range []string{"面板二进制不可用", "部署.env不可用", "前端目录不可用", "root"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("reasons missing %q: %v", want, capability.Reasons)
		}
	}
}

func TestValidateServiceUnitName(t *testing.T) {
	for _, value := range []string{"", "bad name", "rm;-rf", "../escape"} {
		if err := validateServiceUnitName(value); err == nil {
			t.Fatalf("validateServiceUnitName(%q) = nil, want error", value)
		}
	}
	for _, value := range []string{"flyx-panel", "flux-panel-backend", "flyx_panel@1"} {
		if err := validateServiceUnitName(value); err != nil {
			t.Fatalf("validateServiceUnitName(%q) = %v, want nil", value, err)
		}
	}
}

func TestValidateDeployDir(t *testing.T) {
	for _, value := range []string{"relative/path", "/bad dir", "/bad;dir", "/bad$(x)"} {
		if err := validateDeployDir(value); err == nil {
			t.Fatalf("validateDeployDir(%q) = nil, want error", value)
		}
	}
	for _, value := range []string{"/opt/flyx-panel", "/opt/flvx-panel", "/root/panel-1"} {
		if err := validateDeployDir(value); err != nil {
			t.Fatalf("validateDeployDir(%q) = %v, want nil", value, err)
		}
	}
}

func TestBackendAssetNameMatchesArch(t *testing.T) {
	exec := &systemUpgradeExecutor{deployDir: "/opt/flyx-panel"}
	name := exec.backendAssetName()
	if name != "paneld-linux-amd64" && name != "paneld-linux-arm64" {
		t.Fatalf("backendAssetName() = %q", name)
	}
}

func TestHealthURLParsesBackendPort(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")

	cases := []struct {
		value, want string
	}{
		{"BACKEND_PORT=6365\n", "http://127.0.0.1:6365/flow/test"},
		{"BACKEND_PORT=127.0.0.1:6365\n", "http://127.0.0.1:6365/flow/test"},
		{"BACKEND_PORT=8443\n", "http://127.0.0.1:8443/flow/test"},
	}
	for _, tc := range cases {
		if err := os.WriteFile(envPath, []byte(tc.value), 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		exec := &systemUpgradeExecutor{deployDir: dir}
		if got := exec.healthURL(); got != tc.want {
			t.Fatalf("healthURL() with %q = %q, want %q", tc.value, got, tc.want)
		}
	}

	// Missing BACKEND_PORT falls back to the default.
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=x\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	exec := &systemUpgradeExecutor{deployDir: dir}
	if got := exec.healthURL(); got != "http://127.0.0.1:6365/flow/test" {
		t.Fatalf("healthURL() default = %q", got)
	}
}

func TestHelperScriptEmbedsValidatedValues(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("BACKEND_PORT=7001\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	exec := &systemUpgradeExecutor{deployDir: dir, serviceUnit: "flyx-panel"}
	script, err := exec.helperScript()
	if err != nil {
		t.Fatalf("helperScript() error = %v", err)
	}
	for _, want := range []string{
		`DEPLOY_DIR="` + dir + `"`,
		`SERVICE="flyx-panel"`,
		`HEALTH_URL="http://127.0.0.1:7001/flow/test"`,
		"systemctl stop",
		"paneld.upgrade.old",
		// 成功后清理 .env 备份，失败回滚时恢复 .env
		`rm -f "$DEPLOY_DIR/.env.upgrade.bak"`,
		`mv "$DEPLOY_DIR/.env.upgrade.bak" "$DEPLOY_DIR/.env"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("helper script missing %q:\n%s", want, script)
		}
	}

	unsafe := &systemUpgradeExecutor{deployDir: "/bad dir", serviceUnit: "flyx-panel"}
	if _, err := unsafe.helperScript(); err == nil {
		t.Fatal("helperScript() with unsafe dir = nil, want error")
	}
}

func TestUpdateEnvVersionReplacesExistingValue(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("FLYX_VERSION=2.1.8\nJWT_SECRET=test\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	exec := &systemUpgradeExecutor{deployDir: dir}
	if err := exec.updateEnvVersion(envPath, "2.2.0"); err != nil {
		t.Fatalf("updateEnvVersion() error = %v", err)
	}
	data, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !strings.Contains(string(data), "FLYX_VERSION=2.2.0") || strings.Contains(string(data), "FLYX_VERSION=2.1.8") {
		t.Fatalf("env not updated: %q", string(data))
	}
	if !strings.Contains(string(data), "JWT_SECRET=test") {
		t.Fatalf("unrelated env lost: %q", string(data))
	}
}

func TestUpdateEnvVersionAppendsMissingValue(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	exec := &systemUpgradeExecutor{deployDir: dir}
	if err := exec.updateEnvVersion(envPath, "3.0.0"); err != nil {
		t.Fatalf("updateEnvVersion() error = %v", err)
	}
	data, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !strings.Contains(string(data), "FLYX_VERSION=3.0.0") {
		t.Fatalf("version not appended: %q", string(data))
	}
}

func TestUpdateEnvVersionRejectsUnsafeValue(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	exec := &systemUpgradeExecutor{deployDir: dir}
	if err := exec.updateEnvVersion(envPath, "3.0.0\nrm -rf /"); err == nil {
		t.Fatal("updateEnvVersion() with control characters = nil, want error")
	}
}

func TestUpdateEnvVersionPreservesFileMode(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	exec := &systemUpgradeExecutor{deployDir: dir}
	if err := exec.updateEnvVersion(envPath, "2.2.0"); err != nil {
		t.Fatalf("updateEnvVersion() error = %v", err)
	}
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("env mode = %o, want 0600", got)
	}
}

func TestUpgradeBackupUsesStablePathAndRestoreRestoresOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "paneld")
	if err := os.WriteFile(path, []byte("original"), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	exec := &systemUpgradeExecutor{deployDir: dir, serviceUnit: "flyx-panel"}
	backupPath, err := exec.backupFile(path)
	if err != nil {
		t.Fatalf("backupFile() error = %v", err)
	}
	if backupPath != path+".upgrade.bak" {
		t.Fatalf("backup path = %q, want %q", backupPath, path+".upgrade.bak")
	}
	if err := os.WriteFile(path, []byte("mutated"), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	if err := exec.restoreBackup(path); err != nil {
		t.Fatalf("restoreBackup() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(data) != "original" {
		t.Fatalf("restored content = %q, want original", string(data))
	}
}

func TestRestoreBackupPreservesOriginalFileMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("FLYX_VERSION=2.1.8\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	exec := &systemUpgradeExecutor{deployDir: dir, serviceUnit: "flyx-panel"}
	if _, err := exec.backupFile(path); err != nil {
		t.Fatalf("backupFile() error = %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if err := exec.restoreBackup(path); err != nil {
		t.Fatalf("restoreBackup() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("restored mode = %o, want 0600", got)
	}
}

func TestVerifyReleaseChecksumMatches(t *testing.T) {
	data := []byte("binary-content")
	sum := sha256.Sum256(data)

	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		if strings.HasSuffix(url, ".sha256") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(hex.EncodeToString(sum[:]) + "  paneld-linux-amd64\n")),
			}, nil
		}
		if strings.HasSuffix(url, ".sha256.sig") {
			// 旧发布无签名文件:兼容路径,跳过验签。
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader("not found")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(data)),
		}, nil
	}

	h := &Handler{}
	if err := h.verifyReleaseChecksum("2.2.0", "paneld-linux-amd64", data); err != nil {
		t.Fatalf("verifyReleaseChecksum() error = %v", err)
	}
}

func TestVerifyReleaseChecksumRejectsMismatch(t *testing.T) {
	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(strings.Repeat("0", 64) + "  paneld-linux-amd64\n")),
		}, nil
	}

	h := &Handler{}
	if err := h.verifyReleaseChecksum("2.2.0", "paneld-linux-amd64", []byte("content")); err == nil ||
		!strings.Contains(err.Error(), "校验和不匹配") {
		t.Fatalf("verifyReleaseChecksum() error = %v, want checksum mismatch", err)
	}
}

func TestVerifyReleaseChecksumRejectsMalformedFile(t *testing.T) {
	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("not a checksum\n")),
		}, nil
	}

	h := &Handler{}
	if err := h.verifyReleaseChecksum("2.2.0", "paneld-linux-amd64", []byte("content")); err == nil ||
		!strings.Contains(err.Error(), "格式无效") {
		t.Fatalf("verifyReleaseChecksum() error = %v, want malformed error", err)
	}
}

func TestDownloadReleaseAssetUsesGithubProxyWhenEnabled(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	repoStore, err := repo.Open(dbPath)
	if err != nil {
		t.Fatalf("repo.Open() error = %v", err)
	}
	defer repoStore.Close()

	h := &Handler{repo: repoStore}
	originalBase := systemUpgradeReleaseBaseURL
	systemUpgradeReleaseBaseURL = "https://example.invalid"
	t.Cleanup(func() { systemUpgradeReleaseBaseURL = originalBase })

	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()

	var gotURL string
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		gotURL = url
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("new-binary")),
		}, nil
	}

	now := time.Now().UnixMilli()
	if err := repoStore.UpsertConfig("github_proxy_enabled", "true", now); err != nil {
		t.Fatalf("UpsertConfig() github_proxy_enabled error = %v", err)
	}
	if err := repoStore.UpsertConfig("github_proxy_url", "https://proxy.example.com", now); err != nil {
		t.Fatalf("UpsertConfig() github_proxy_url error = %v", err)
	}

	data, err := h.downloadReleaseAsset("2.2.0", "paneld-linux-amd64")
	if err != nil {
		t.Fatalf("downloadReleaseAsset() error = %v", err)
	}
	if string(data) != "new-binary" {
		t.Fatalf("downloadReleaseAsset() data = %q", string(data))
	}

	wantURL := "https://proxy.example.com/https://example.invalid/Fyzzp0o0/RePanel/releases/download/2.2.0/paneld-linux-amd64"
	if gotURL != wantURL {
		t.Fatalf("download URL = %q, want %q", gotURL, wantURL)
	}
}

func TestDownloadReleaseAssetRejectsOversizedBody(t *testing.T) {
	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), maxSystemUpgradeAssetBytes+1))),
		}, nil
	}

	h := &Handler{}
	_, err := h.downloadReleaseAsset("2.2.0", "paneld-linux-amd64")
	if err == nil || !strings.Contains(err.Error(), "过大") {
		t.Fatalf("downloadReleaseAsset() error = %v, want oversized error", err)
	}
}

func TestSystemVersionRejectsWrongMethod(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/version", nil)
	rr := httptest.NewRecorder()

	h.systemVersion(rr, req)

	if !strings.Contains(rr.Body.String(), "请求失败") {
		t.Fatalf("expected wrong-method response, got %s", rr.Body.String())
	}
}

func TestSystemUpgradeRejectsConcurrentRequests(t *testing.T) {
	h := &Handler{}
	h.systemUpgradeMu.Lock()
	defer h.systemUpgradeMu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/upgrade", strings.NewReader(`{"channel":"stable"}`))
	rr := httptest.NewRecorder()

	h.systemUpgrade(rr, req)

	if !strings.Contains(rr.Body.String(), systemUpgradeConflictError) {
		t.Fatalf("expected conflict message, got %s", rr.Body.String())
	}
}

func TestSystemUpgradeFailsFastBeforeMutatingFiles(t *testing.T) {
	dir := t.TempDir()
	binaryPath, envPath, _ := setupUpgradeTestEnv(t, dir)
	t.Setenv(panelDeployDirEnv, dir)
	t.Setenv(panelServiceUnitEnv, "flyx-panel")
	// Not root and no systemd: capability must fail before anything is touched.
	originalRoot := systemUpgradeIsRoot
	systemUpgradeIsRoot = func() bool { return false }
	defer func() { systemUpgradeIsRoot = originalRoot }()

	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/upgrade", strings.NewReader(`{"channel":"stable"}`))
	rr := httptest.NewRecorder()

	h.systemUpgrade(rr, req)

	if !strings.Contains(rr.Body.String(), "当前环境不支持面板自升级") {
		t.Fatalf("expected fail-fast capability error, got %s", rr.Body.String())
	}
	if _, err := os.Stat(binaryPath + ".upgrade.bak"); !os.IsNotExist(err) {
		t.Fatalf("expected no binary backup, got err=%v", err)
	}
	if _, err := os.Stat(envPath + ".upgrade.bak"); !os.IsNotExist(err) {
		t.Fatalf("expected no env backup, got err=%v", err)
	}
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatalf("ReadFile() binary error = %v", err)
	}
	if string(data) != "OLD-BINARY" {
		t.Fatalf("binary mutated unexpectedly: %q", string(data))
	}
}

func TestSystemUpgradeRejectsBrokenReleaseBeforeMutatingFiles(t *testing.T) {
	dir := t.TempDir()
	binaryPath, envPath, _ := setupUpgradeTestEnv(t, dir)
	fakeSystemdEnvironment(t, dir)

	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()
	// The backend asset exists but its checksum does not match.
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		if strings.HasSuffix(url, ".sha256") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(strings.Repeat("0", 64) + "  x\n")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader([]byte("NEW-BINARY"))),
		}, nil
	}

	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/upgrade", strings.NewReader(`{"version":"2.2.0","channel":"stable"}`))
	rr := httptest.NewRecorder()

	h.systemUpgrade(rr, req)

	if !strings.Contains(rr.Body.String(), "校验和不匹配") {
		t.Fatalf("expected checksum error, got %s", rr.Body.String())
	}
	if _, err := os.Stat(binaryPath + ".upgrade.bak"); !os.IsNotExist(err) {
		t.Fatalf("expected no binary backup, got err=%v", err)
	}
	if _, err := os.Stat(envPath + ".upgrade.bak"); !os.IsNotExist(err) {
		t.Fatalf("expected no env backup, got err=%v", err)
	}
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatalf("ReadFile() binary error = %v", err)
	}
	if string(data) != "OLD-BINARY" {
		t.Fatalf("binary mutated unexpectedly: %q", string(data))
	}
}

// buildTestFrontendTarball returns a gzip'd tar holding dist files (an
// index.html at its root), like the release pipeline produces.
func buildTestFrontendTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	index := []byte("<!doctype html><title>new</title>")
	if err := tw.WriteHeader(&tar.Header{Name: "index.html", Mode: 0o644, Size: int64(len(index))}); err != nil {
		t.Fatalf("tar WriteHeader error = %v", err)
	}
	if _, err := tw.Write(index); err != nil {
		t.Fatalf("tar Write error = %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close error = %v", err)
	}
	return buf.Bytes()
}

func TestSystemUpgradeFullFlowWritesNewFilesAndStartsHelper(t *testing.T) {
	dir := t.TempDir()
	binaryPath, envPath, webPath := setupUpgradeTestEnv(t, dir)
	fakeSystemdEnvironment(t, dir)

	binaryData := []byte("NEW-BINARY")
	frontendData := buildTestFrontendTarball(t)
	backendAsset := (&systemUpgradeExecutor{}).backendAssetName()

	originalGet := systemUpgradeHTTPGet
	defer func() { systemUpgradeHTTPGet = originalGet }()
	systemUpgradeHTTPGet = func(client *http.Client, url string) (*http.Response, error) {
		switch {
		case strings.HasSuffix(url, backendAsset+".sha256"):
			sum := sha256.Sum256(binaryData)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(hex.EncodeToString(sum[:]) + "  " + backendAsset + "\n"))}, nil
		case strings.HasSuffix(url, backendAsset):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(binaryData))}, nil
		case strings.HasSuffix(url, frontendAssetName+".sha256"):
			sum := sha256.Sum256(frontendData)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(hex.EncodeToString(sum[:]) + "  " + frontendAssetName + "\n"))}, nil
		case strings.HasSuffix(url, frontendAssetName):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(frontendData))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
	}

	var startedUnit, startedScript string
	originalStart := systemUpgradeStartHelper
	systemUpgradeStartHelper = func(ctx context.Context, helperUnit, scriptPath string) (string, error) {
		startedUnit, startedScript = helperUnit, scriptPath
		return helperUnit, nil
	}
	defer func() { systemUpgradeStartHelper = originalStart }()

	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/upgrade", strings.NewReader(`{"version":"2.2.0","channel":"stable"}`))
	rr := httptest.NewRecorder()

	h.systemUpgrade(rr, req)

	body := rr.Body.String()
	var resp struct {
		Code int                  `json:"code"`
		Data systemUpgradeRunData `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Unmarshal() error = %v: %s", err, body)
	}
	if resp.Code != 0 {
		t.Fatalf("code = %d, want 0 (success): %s", resp.Code, body)
	}
	if resp.Data.Version != "2.2.0" || resp.Data.HelperUnit == "" {
		t.Fatalf("unexpected run data: %+v", resp.Data)
	}

	// The new binary is staged and the frontend extracted, but the running
	// files are untouched: the helper swaps them after the panel stops.
	newBinary, err := os.ReadFile(binaryPath + ".new")
	if err != nil {
		t.Fatalf("ReadFile(new binary) error = %v", err)
	}
	if string(newBinary) != "NEW-BINARY" {
		t.Fatalf("new binary content = %q", string(newBinary))
	}
	if _, err := os.Stat(filepath.Join(webPath+".new", "index.html")); err != nil {
		t.Fatalf("new web missing index.html: %v", err)
	}
	oldBinary, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatalf("ReadFile(binary) error = %v", err)
	}
	if string(oldBinary) != "OLD-BINARY" {
		t.Fatalf("running binary mutated: %q", string(oldBinary))
	}

	envData, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("ReadFile(env) error = %v", err)
	}
	if !strings.Contains(string(envData), "FLYX_VERSION=2.2.0") {
		t.Fatalf("env version not updated: %q", string(envData))
	}

	script, err := os.ReadFile(filepath.Join(dir, "upgrade.sh"))
	if err != nil {
		t.Fatalf("ReadFile(upgrade.sh) error = %v", err)
	}
	if !strings.Contains(string(script), `SERVICE="flyx-panel"`) {
		t.Fatalf("upgrade.sh missing service name: %q", string(script))
	}
	if startedScript != filepath.Join(dir, "upgrade.sh") {
		t.Fatalf("helper started with %q, want %q", startedScript, filepath.Join(dir, "upgrade.sh"))
	}
	if !strings.HasPrefix(startedUnit, "flyx-panel-upgrade-") {
		t.Fatalf("helper unit = %q", startedUnit)
	}
}

func TestDecodeSystemUpgradeRequestRejectsTruncatedJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/check-updates", strings.NewReader(`{"channel":"stable"`))
	var payload systemUpgradeRequest

	if err := decodeSystemUpgradeRequest(req, &payload); err == nil {
		t.Fatal("expected truncated JSON to be rejected")
	}
}

func TestDecodeSystemUpgradeRequestAllowsEmptyBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/check-updates", strings.NewReader(""))
	var payload systemUpgradeRequest

	if err := decodeSystemUpgradeRequest(req, &payload); err != nil {
		t.Fatalf("expected empty body to be accepted, got %v", err)
	}
}

func TestSystemUpgradeVersionDataSurfacesLookupFailureReason(t *testing.T) {
	data, err := json.Marshal(systemUpgradeVersionData{Reason: "GitHub unavailable"})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if !strings.Contains(string(data), `"reason":"GitHub unavailable"`) {
		t.Fatalf("expected reason field in JSON, got %s", string(data))
	}
}
