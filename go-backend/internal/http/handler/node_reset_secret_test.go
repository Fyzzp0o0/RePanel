package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"go-backend/internal/store/repo"
)

// TestNodeResetSecretOfflineRevokesOldSecret: 离线节点重置 = 新密钥入库、
// 旧密钥作废,响应带警告。
func TestNodeResetSecretOfflineRevokesOldSecret(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "reset-secret.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "unit-test-secret")
	nodeID := mustCreateLatencyNode(t, r, "rotate-node", 0, 0)
	oldSecret, err := r.GetNodeSecret(nodeID)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/node/reset-secret",
		strings.NewReader(`{"id":`+fmt.Sprintf("%d", nodeID)+`}`))
	rec := httptest.NewRecorder()
	h.nodeResetSecret(rec, req)

	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Secret  string `json:"secret"`
			Warning string `json:"warning"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Code != 0 {
		t.Fatalf("code = %d, want 0 (%s)", out.Code, rec.Body.String())
	}
	if out.Data.Secret == "" || out.Data.Secret == oldSecret {
		t.Fatalf("secret not rotated: %q", out.Data.Secret)
	}
	if out.Data.Warning == "" {
		t.Fatalf("offline reset must return a warning, got %s", rec.Body.String())
	}
	// 旧密钥已失效
	if n, _ := r.GetNodeBySecret(oldSecret); n != nil {
		t.Fatalf("old secret still valid after reset")
	}
	if n, _ := r.GetNodeBySecret(out.Data.Secret); n == nil || n.ID != nodeID {
		t.Fatalf("new secret not registered")
	}
}
