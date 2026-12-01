package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"go-backend/internal/http/response"
	"go-backend/internal/store/repo"
)

func TestNodeInstallPanelAddress(t *testing.T) {
	var limited atomic.Bool
	var calls atomic.Int32
	fakeGitHub(t, &limited, &calls)
	r, err := repo.Open(filepath.Join(t.TempDir(), "node-install.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "unit-test-secret")
	nodeID := mustCreateLatencyNode(t, r, "install-node", 0, 0)

	for _, tc := range []struct {
		name    string
		address string
		missing bool
		valid   bool
	}{
		{name: "missing", missing: true},
		{name: "empty"},
		{name: "whitespace", address: " \t\n "},
		{name: "path-only", address: "/api/v1"},
		{name: "backend-url", address: " https://panel.example.com:6365/api/v1/ ", valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.missing {
				if err := r.UpsertConfig("ip", tc.address, 0); err != nil {
					t.Fatal(err)
				}
			}
			// Bare-metal deployment has one install mode: the systemd script.
			// Every requested mode maps onto it.
			for _, mode := range []string{"script", "docker", "docker-compose", "all", ""} {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/node/install",
					strings.NewReader(fmt.Sprintf(`{"id":%d,"mode":%q}`, nodeID, mode)))
				rec := httptest.NewRecorder()
				h.nodeInstall(rec, req)
				var out response.R
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if !tc.valid {
					if out.Code != -1 || !strings.Contains(out.Msg, "面板后端地址") || out.Data != nil {
						t.Fatalf("%s generated command with no address: %+v", mode, out)
					}
					if calls.Load() != 0 {
						t.Fatal("looked up releases before validating the panel address")
					}
					continue
				}
				if out.Code != 0 || !strings.Contains(rec.Body.String(), "panel.example.com:6365") {
					t.Fatalf("%s: %s", mode, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), "https://panel.example.com:6365/api/v1/") {
					t.Fatalf("%s did not normalize backend URL: %s", mode, rec.Body.String())
				}
			}
		})
	}
}

// TestNodeInstallCommandIsSystemdOnly checks the generated command installs
// the agent as a native service and never references Docker images.
func TestNodeInstallCommandIsSystemdOnly(t *testing.T) {
	var limited atomic.Bool
	var calls atomic.Int32
	fakeGitHub(t, &limited, &calls)
	r, err := repo.Open(filepath.Join(t.TempDir(), "node-install.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if err := r.UpsertConfig("ip", "panel.example.com:6365", 0); err != nil {
		t.Fatal(err)
	}
	h := New(r, "unit-test-secret")
	nodeID := mustCreateLatencyNode(t, r, "install-node", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/node/install",
		strings.NewReader(fmt.Sprintf(`{"id":%d,"mode":"all"}`, nodeID)))
	rec := httptest.NewRecorder()
	h.nodeInstall(rec, req)

	var out struct {
		Code int                 `json:"code"`
		Data nodeInstallCommands `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Code != 0 {
		t.Fatalf("code = %d, want 0: %s", out.Code, rec.Body.String())
	}
	if out.Data.Script == "" {
		t.Fatal("script install command is empty")
	}
	for _, want := range []string{
		"releases/download/agent-v1.0.0/install.sh",
		"panel.example.com:6365",
		"-s install-node",
	} {
		if !strings.Contains(out.Data.Script, want) {
			t.Fatalf("install command missing %q: %s", want, out.Data.Script)
		}
	}
	for _, forbidden := range []string{"docker", "ghcr.io", "compose"} {
		if strings.Contains(out.Data.Script, forbidden) {
			t.Fatalf("install command references %q: %s", forbidden, out.Data.Script)
		}
	}
}

// TestNodeInstallProxyCommandPrefersProxyURL checks the GitHub proxy path.
func TestNodeInstallProxyCommandPrefersProxyURL(t *testing.T) {
	var limited atomic.Bool
	var calls atomic.Int32
	fakeGitHub(t, &limited, &calls)
	r, err := repo.Open(filepath.Join(t.TempDir(), "node-install.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if err := r.UpsertConfig("ip", "panel.example.com:6365", 0); err != nil {
		t.Fatal(err)
	}
	h := New(r, "unit-test-secret")
	nodeID := mustCreateLatencyNode(t, r, "install-node", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/node/install",
		strings.NewReader(fmt.Sprintf(`{"id":%d,"mode":"script"}`, nodeID)))
	rec := httptest.NewRecorder()
	h.nodeInstall(rec, req)

	var out struct {
		Data nodeInstallCommands `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// The default GitHub proxy is enabled; the URL is prefixed accordingly.
	if !strings.Contains(out.Data.Script, "PROXY_ENABLED=true PROXY_URL=") {
		t.Fatalf("install command missing proxy variables: %s", out.Data.Script)
	}
}
