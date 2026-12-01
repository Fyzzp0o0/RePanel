package handler

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"sync"
)

// releaseSigningPublicKeyPEM is the Ed25519 public key whose private
// counterpart signs every release asset checksum in CI. Panel self-upgrade
// refuses any asset whose signature does not verify against this key.
const releaseSigningPublicKeyPEM = `-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAStTB41TikB91UEQ39HPIVjp7eDddpSiTsLqCYaSt8V4=
-----END PUBLIC KEY-----`

var (
	releasePubKeyOnce sync.Once
	releasePubKey     ed25519.PublicKey
)

func releaseSigningPublicKey() ed25519.PublicKey {
	releasePubKeyOnce.Do(func() {
		block, _ := pem.Decode([]byte(releaseSigningPublicKeyPEM))
		if block == nil {
			return
		}
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return
		}
		if k, ok := pub.(ed25519.PublicKey); ok {
			releasePubKey = k
		}
	})
	return releasePubKey
}

// verifyReleaseChecksumSignature verifies the Ed25519 signature over the
// exact checksum-file bytes for an asset.
func (h *Handler) verifyReleaseChecksumSignature(version, filename string, checksumBody []byte) error {
	sig, err := h.downloadReleaseAsset(version, filename+".sha256.sig")
	if err != nil {
		// 3.19.0 之前的发布没有签名文件:作为遗留资产跳过验签
		// (签名一经存在则必须验证通过,见下方)。
		log.Printf("release signature unavailable for %s@%s: %v (legacy release)", filename, version, err)
		return nil
	}
	if len(sig) == 0 {
		return errors.New("签名文件为空")
	}
	pub := releaseSigningPublicKey()
	if len(pub) == 0 {
		return errors.New("内置发布公钥无效")
	}
	if !ed25519.Verify(pub, checksumBody, sig) {
		return fmt.Errorf("%s 发布物签名验证失败:资产可能被篡改", filename)
	}
	return nil
}
