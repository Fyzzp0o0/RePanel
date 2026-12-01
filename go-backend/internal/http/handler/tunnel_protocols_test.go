package handler

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestValidateTunnelProtocol(t *testing.T) {
	// 产品策略:链路协议只保留 Secure/SecureX,其余历史协议一律拒绝。
	for _, p := range []string{"secure", "securex", "SECURE", " SecureX "} {
		if err := validateTunnelProtocol(p); err != nil {
			t.Fatalf("validateTunnelProtocol(%q) = %v, want nil", p, err)
		}
	}
	for _, p := range []string{"tls", "mtls", "mtcp", "ws", "wss", "mws", "mwss", "kcp", "tcp", "udp", "socks5", "quic", "invalid"} {
		if err := validateTunnelProtocol(p); err == nil {
			t.Fatalf("validateTunnelProtocol(%q) = nil, want error", p)
		}
	}
	if err := validateTunnelProtocol(""); err != nil {
		t.Fatalf("validateTunnelProtocol(\"\") = %v, want nil", err)
	}
}

func TestNormalizeTunnelProtocol(t *testing.T) {
	if got := normalizeTunnelProtocol(""); got != TunnelProtocolSecure {
		t.Fatalf("normalizeTunnelProtocol(\"\") = %q, want secure", got)
	}
	if got := normalizeTunnelProtocol(" SECUREX "); got != "securex" {
		t.Fatalf("normalizeTunnelProtocol(\" SECUREX \") = %q, want securex", got)
	}
}

func TestIsSecureTunnelProtocol(t *testing.T) {
	for _, p := range []string{"secure", "securex", "SecureX"} {
		if !isSecureTunnelProtocol(p) {
			t.Fatalf("isSecureTunnelProtocol(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"tls", "mtls", "kcp", ""} {
		if isSecureTunnelProtocol(p) {
			t.Fatalf("isSecureTunnelProtocol(%q) = true, want false", p)
		}
	}
}

func TestNewTunnelSecret(t *testing.T) {
	a, b := newTunnelSecret(), newTunnelSecret()
	if a == b {
		t.Fatal("newTunnelSecret should be unique per call")
	}
	if len(a) != 64 {
		t.Fatalf("newTunnelSecret length = %d, want 64", len(a))
	}
	raw, err := hex.DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Fatalf("newTunnelSecret is not 32-byte hex: %v", err)
	}
}

func TestTunnelRuleID(t *testing.T) {
	if got := tunnelRuleID(7); got != "rule-7" {
		t.Fatalf("tunnelRuleID(7) = %q, want rule-7", got)
	}
}

// TestSecureChainConfigMetadata verifies the secure/securex metadata keys
// reach both the chain connector/dialer and the service handler/listener.
func TestSecureChainConfigMetadata(t *testing.T) {
	nodes := map[int64]*nodeRecord{
		1: {ID: 1, Name: "entry", ServerIP: "10.0.0.1", ServerIPv4: "10.0.0.1", TCPListenAddr: "[::]"},
		2: {ID: 2, Name: "exit", ServerIP: "10.0.0.2", ServerIPv4: "10.0.0.2", TCPListenAddr: "[::]"},
	}
	targets := []tunnelRuntimeNode{
		{NodeID: 2, Protocol: "secure", Port: 10001},
	}
	chain, err := buildTunnelChainConfig(7, 1, targets, nodes, "", "secret-hex", "tcp")
	if err != nil {
		t.Fatal(err)
	}
	hops := chain["hops"].([]map[string]interface{})
	nodeItems := hops[0]["nodes"].([]map[string]interface{})
	item := nodeItems[0]
	connector := item["connector"].(map[string]interface{})
	if connector["metadata"].(map[string]interface{})[tunnelMetadataSecretKey] != "secret-hex" {
		t.Fatalf("connector missing %s: %+v", tunnelMetadataSecretKey, connector)
	}
	if connector["metadata"].(map[string]interface{})[tunnelMetadataRuleIDKey] != "rule-7" {
		t.Fatalf("connector missing %s: %+v", tunnelMetadataRuleIDKey, connector)
	}
	dialer := item["dialer"].(map[string]interface{})
	if dialer["metadata"].(map[string]interface{})[tunnelMetadataSecretKey] != "secret-hex" {
		t.Fatalf("dialer missing %s: %+v", tunnelMetadataSecretKey, dialer)
	}
	if dialer["metadata"].(map[string]interface{})[tunnelMetadataRuleIDKey] != "rule-7" {
		t.Fatalf("dialer missing %s: %+v", tunnelMetadataRuleIDKey, dialer)
	}

	services := buildTunnelChainServiceConfig(7, targets[0], nodes[2], 1, "secret-hex")
	svc := services[0]
	handlerCfg := svc["handler"].(map[string]interface{})
	if handlerCfg["metadata"].(map[string]interface{})[tunnelMetadataSecretKey] != "secret-hex" {
		t.Fatalf("handler missing %s: %+v", tunnelMetadataSecretKey, handlerCfg)
	}
	listener := svc["listener"].(map[string]interface{})
	if listener["metadata"].(map[string]interface{})[tunnelMetadataSecretKey] != "secret-hex" {
		t.Fatalf("listener missing %s: %+v", tunnelMetadataSecretKey, listener)
	}
	if listener["metadata"].(map[string]interface{})[tunnelMetadataRuleIDKey] != "rule-7" {
		t.Fatalf("listener missing %s: %+v", tunnelMetadataRuleIDKey, listener)
	}
}

// TestNonSecureChainConfigOmitsMetadata verifies non-secure protocols carry
// no secure metadata (backwards compatibility).
func TestNonSecureChainConfigOmitsMetadata(t *testing.T) {
	nodes := map[int64]*nodeRecord{
		1: {ID: 1, Name: "entry", ServerIP: "10.0.0.1", ServerIPv4: "10.0.0.1", TCPListenAddr: "[::]"},
		2: {ID: 2, Name: "exit", ServerIP: "10.0.0.2", ServerIPv4: "10.0.0.2", TCPListenAddr: "[::]"},
	}
	targets := []tunnelRuntimeNode{
		{NodeID: 2, Protocol: "tls", Port: 10001},
	}
	chain, err := buildTunnelChainConfig(7, 1, targets, nodes, "", "secret-hex", "tcp")
	if err != nil {
		t.Fatal(err)
	}
	hops := chain["hops"].([]map[string]interface{})
	nodeItems := hops[0]["nodes"].([]map[string]interface{})
	item := nodeItems[0]
	connector := item["connector"].(map[string]interface{})
	if connector["metadata"] != nil {
		if _, ok := connector["metadata"].(map[string]interface{})[tunnelMetadataSecretKey]; ok {
			t.Fatal("tls connector must not carry secure metadata")
		}
	}
	dialer := item["dialer"].(map[string]interface{})
	if dialer["metadata"] != nil {
		if _, ok := dialer["metadata"].(map[string]interface{})[tunnelMetadataSecretKey]; ok {
			t.Fatal("tls dialer must not carry secure metadata")
		}
	}
}

func TestSecureMetadataKeysStable(t *testing.T) {
	// The agent (go-gost) reads these exact keys; keep them in sync.
	if tunnelMetadataSecretKey != "secure.secret" {
		t.Fatalf("tunnelMetadataSecretKey = %q", tunnelMetadataSecretKey)
	}
	if tunnelMetadataRuleIDKey != "secure.ruleId" {
		t.Fatalf("tunnelMetadataRuleIDKey = %q", tunnelMetadataRuleIDKey)
	}
	if !strings.HasPrefix(tunnelRuleID(1), "rule-") {
		t.Fatal("rule id must use the verified rule-<id> format")
	}
}
