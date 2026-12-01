package repo

import (
	"database/sql"
	"path/filepath"
	"testing"

	"go-backend/internal/store/model"
)

func TestBootstrapTokenLifecycle(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "bootstrap.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })

	n := &model.Node{ID: 1, Name: "n1", Secret: "old-secret", ServerIP: "10.0.0.1", ServerIPV4: sqlNullString("10.0.0.1"), Version: sqlNullString("1.0.0"), Status: 1}
	if err := r.DB().Create(n).Error; err != nil {
		t.Fatal(err)
	}

	if err := r.SetNodeBootstrapToken(1, "tok-123"); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetNodeByBootstrapToken("tok-123")
	if err != nil || got == nil || got.ID != 1 {
		t.Fatalf("lookup by token: %v %v", got, err)
	}
	if got, _ := r.GetNodeByBootstrapToken(""); got != nil {
		t.Fatalf("empty token must not match, got %v", got)
	}

	if err := r.RotateNodeSecretAndClearToken(1, "new-secret"); err != nil {
		t.Fatal(err)
	}
	bySecret, _ := r.GetNodeBySecret("new-secret")
	if bySecret == nil || bySecret.ID != 1 {
		t.Fatalf("secret not rotated, got %v", bySecret)
	}
	if old, _ := r.GetNodeBySecret("old-secret"); old != nil {
		t.Fatalf("old secret still valid after rotation")
	}
	if got, _ := r.GetNodeByBootstrapToken("tok-123"); got != nil {
		t.Fatalf("token must be consumed after rotation")
	}
}

func sqlNullString(v string) sql.NullString { return sql.NullString{String: v, Valid: true} }
