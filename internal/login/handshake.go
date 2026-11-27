package login

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
)

// parsePublicKey 解析 base64 编码的 DER 公钥，必须是 P-384 上的 EC 公钥。
func parsePublicKey(b64 string) (*ecdsa.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("解码公钥: %w", err)
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("解析公钥: %w", err)
	}
	pub, ok := key.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P384() {
		return nil, fmt.Errorf("需要 P-384 的 EC 公钥")
	}
	return pub, nil
}

// marshalPublicKey 把公钥编码为 base64 的 DER，即登录协议里 x5u 与 identityPublicKey 的形式。
func marshalPublicKey(pub *ecdsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("编码公钥: %w", err)
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// sharedKey 计算会话密钥：SHA-256(盐 || ECDH 共享密钥)。
func sharedKey(salt []byte, priv *ecdsa.PrivateKey, client *ecdsa.PublicKey) ([32]byte, error) {
	var key [32]byte
	local, err := priv.ECDH()
	if err != nil {
		return key, fmt.Errorf("本方密钥不能用于 ECDH: %w", err)
	}
	remote, err := client.ECDH()
	if err != nil {
		return key, fmt.Errorf("对方公钥不能用于 ECDH: %w", err)
	}
	secret, err := local.ECDH(remote)
	if err != nil {
		return key, fmt.Errorf("计算共享密钥: %w", err)
	}
	return sha256.Sum256(append(append([]byte(nil), salt...), secret...)), nil
}

// Handshake 是服务端的加密握手材料：一把临时 P-384 私钥和一个 16 字节的盐。
type Handshake struct {
	priv *ecdsa.PrivateKey
	salt [16]byte
	x5u  string
}

// NewHandshake 生成一对新的握手材料。每个连接都应当使用独立的一对。
func NewHandshake() (*Handshake, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成握手密钥: %w", err)
	}
	h := &Handshake{priv: priv}
	if _, err := rand.Read(h.salt[:]); err != nil {
		return nil, fmt.Errorf("生成盐: %w", err)
	}
	if h.x5u, err = marshalPublicKey(&priv.PublicKey); err != nil {
		return nil, err
	}
	return h, nil
}

// Token 返回放进 ServerToClientHandshake 的 JWT：头部带服务端公钥，负载带盐。
func (h *Handshake) Token() (string, error) {
	return signToken(h.priv,
		struct {
			Alg string `json:"alg"`
			X5U string `json:"x5u"`
		}{"ES384", h.x5u},
		struct {
			Salt string `json:"salt"`
		}{base64.RawStdEncoding.EncodeToString(h.salt[:])},
	)
}

// Key 用客户端的身份公钥算出会话密钥。
func (h *Handshake) Key(client *ecdsa.PublicKey) ([32]byte, error) {
	return sharedKey(h.salt[:], h.priv, client)
}
