package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"go-backend/internal/security"
	"go-backend/internal/store/repo"
)

// TestNodeResetSecretOnlineRotatesAndReconnects 用模拟 Agent 客户端走真实
// WS 会话协议:接收 RotateSecret → 应答 → 断开 → 用新密钥重连。面板应
// 判定为成功(即使首条响应在断线竞态中丢失,post-check 也能确认)。
func TestNodeResetSecretOnlineRotatesAndReconnects(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "rotate-online.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "unit-test-secret")
	nodeID := mustCreateLatencyNode(t, r, "online-node", 0, 0)
	oldSecret, _ := r.GetNodeSecret(nodeID)

	srv := httptest.NewServer(http.HandlerFunc(h.wsServer.ServeHTTP))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	connect := func(secret string) (*websocket.Conn, error) {
		c, _, err := websocket.DefaultDialer.Dial(
			wsURL+"/system-info?type=1&version=test&http=1&tls=0&socks=1",
			http.Header{"X-Flyx-Secret": []string{secret}},
		)
		return c, err
	}

	var clientLoop func(c *websocket.Conn, secret string)
	clientLoop = func(c *websocket.Conn, secret string) {
		crypto, _ := security.NewAESCrypto(secret)
		for {
			_, payload, err := c.ReadMessage()
			if err != nil {
				return
			}
			var wrap struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if json.Unmarshal(payload, &wrap) != nil || !wrap.Encrypted {
				continue
			}
			plain, err := crypto.Decrypt(wrap.Data)
			if err != nil {
				continue
			}
			var cmd struct {
				Type      string                 `json:"type"`
				Data      map[string]interface{} `json:"data"`
				RequestID string                 `json:"requestId"`
			}
			if json.Unmarshal([]byte(plain), &cmd) != nil {
				continue
			}
			if cmd.Type != "RotateSecret" {
				continue
			}
			newSecret, _ := cmd.Data["secret"].(string)
			// 应答(模拟真实 Agent:响应后立即换钥断连)
			resp := map[string]interface{}{
				"type":      "RotateSecretResponse",
				"success":   true,
				"message":   "ok",
				"requestId": cmd.RequestID,
			}
			respRaw, _ := json.Marshal(resp)
			enc, _ := crypto.Encrypt(respRaw)
			_ = c.WriteJSON(map[string]interface{}{"encrypted": true, "data": enc, "timestamp": time.Now().UnixMilli()})
			_ = c.Close()
			// 用新密钥重连
			time.Sleep(300 * time.Millisecond)
			nc, err := connect(newSecret)
			if err != nil {
				return
			}
			go clientLoop(nc, newSecret)
			return
		}
	}

	c, err := connect(oldSecret)
	if err != nil {
		t.Fatalf("agent connect: %v", err)
	}
	go clientLoop(c, oldSecret)

	time.Sleep(300 * time.Millisecond)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/node/reset-secret",
		strings.NewReader(`{"id":`+jsonInt64(nodeID)+`}`))
	rec := httptest.NewRecorder()
	h.nodeResetSecret(rec, req)

	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Secret  string `json:"secret"`
			Message string `json:"message"`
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
	if out.Data.Warning != "" {
		t.Fatalf("online rotation must not warn: %s", rec.Body.String())
	}
	if out.Data.Message == "" {
		t.Fatalf("expected success message, got %s", rec.Body.String())
	}
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
