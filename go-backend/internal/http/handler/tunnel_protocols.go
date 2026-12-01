package handler

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Secure/SecureX tunnel protocol names.
const (
	TunnelProtocolSecure  = "secure"
	TunnelProtocolSecureX = "securex"
)

// Metadata keys the panel pushes to agents so the secure/securex codec
// can establish the tunnel (see go-gost/x/internal/secure).
const (
	tunnelMetadataSecretKey = "secure.secret"
	tunnelMetadataRuleIDKey = "secure.ruleId"
)

// supportedTunnelProtocols is the set of tunnel protocols the agent can
// render. "secure"/"securex" are the bare-metal Secure/SecureX protocols.
// 产品策略:链路协议只保留 Secure/SecureX(PFG 完全体),其余历史协议
// (TLS/WSS/TCP/MTLS/MWSS/MTCP/KCP)已全部剥离。
var supportedTunnelProtocols = map[string]bool{
	TunnelProtocolSecure:  true,
	TunnelProtocolSecureX: true,
}

// normalizeTunnelProtocol lowercases and trims a protocol name, falling
// back to "secure" when empty.
func normalizeTunnelProtocol(protocol string) string {
	p := strings.ToLower(strings.TrimSpace(protocol))
	if p == "" {
		return TunnelProtocolSecure
	}
	return p
}

// validateTunnelProtocol rejects protocol names the agent cannot render.
func validateTunnelProtocol(protocol string) error {
	p := strings.ToLower(strings.TrimSpace(protocol))
	if p == "" {
		return nil // empty falls back to the tls default
	}
	if !supportedTunnelProtocols[p] {
		return fmt.Errorf("不支持的隧道协议: %s", protocol)
	}
	return nil
}

// isSecureTunnelProtocol reports whether the protocol uses the
// Secure/SecureX codec.
func isSecureTunnelProtocol(protocol string) bool {
	p := strings.ToLower(strings.TrimSpace(protocol))
	return p == TunnelProtocolSecure || p == TunnelProtocolSecureX
}

// newTunnelSecret returns the hex encoding of 32 random bytes, matching
// the verified key material requirements (SecureX needs exactly 32 bytes).
func newTunnelSecret() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("secure: entropy source failed: %v", err))
	}
	return hex.EncodeToString(buf)
}

// tunnelRuleID is the rule identifier carried in the Secure handshake
// (verified format: "rule-<id>").
func tunnelRuleID(tunnelID int64) string {
	return fmt.Sprintf("rule-%d", tunnelID)
}

// validateTunnelSecretForRuntime rejects secure/securex tunnel runtimes
// whose key material is missing: a redeploy with an empty secret would be
// rejected by the agent after wiping the previous runtime.
func validateTunnelSecretForRuntime(state *tunnelCreateState) error {
	if state == nil {
		return nil
	}
	needsSecret := false
	for _, n := range append(append([]tunnelRuntimeNode(nil), state.InNodes...), state.OutNodes...) {
		if isSecureTunnelProtocol(n.Protocol) {
			needsSecret = true
			break
		}
	}
	if !needsSecret {
		for _, hop := range state.ChainHops {
			for _, n := range hop {
				if isSecureTunnelProtocol(n.Protocol) {
					needsSecret = true
					break
				}
			}
			if needsSecret {
				break
			}
		}
	}
	if needsSecret && strings.TrimSpace(state.Secret) == "" {
		return errors.New("secure/securex 隧道缺少密钥: 请重新保存隧道以生成 Secret")
	}
	return nil
}

// validateForwardSecureAccess rejects Secure client access on tunnels whose
// protocol cannot terminate a Secure/SecureX listener.
func validateForwardSecureAccess(tunnel *tunnelRecord, secureAccess int) error {
	if secureAccess == 0 {
		return nil
	}
	if tunnel == nil {
		return errors.New("Secure 接入需要指定隧道")
	}
	if !isSecureTunnelProtocol(tunnel.Protocol) {
		return errors.New("该隧道协议不支持 Secure 接入(仅 secure/securex 隧道可用)")
	}
	return nil
}
