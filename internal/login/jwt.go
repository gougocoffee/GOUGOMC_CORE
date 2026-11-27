package login

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// ErrSignature 表示令牌的签名与给定的公钥不匹配。
var ErrSignature = errors.New("令牌签名无效")

// token 是一个解析后的 JWT。基岩版只用到 ES384。
type token struct {
	alg    string
	x5u    string
	claims []byte
	input  []byte // 头部和负载的原始字节，签名针对它计算
	sig    []byte
}

// parseToken 拆开一个紧凑序列化的 JWT，不做任何验证。
func parseToken(s string) (*token, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("令牌应由三段组成，得到 %d 段", len(parts))
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("解码令牌头: %w", err)
	}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("解码令牌负载: %w", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("解码令牌签名: %w", err)
	}
	var h struct {
		Alg string `json:"alg"`
		X5U string `json:"x5u"`
	}
	if err := json.Unmarshal(header, &h); err != nil {
		return nil, fmt.Errorf("令牌头不是 JSON: %w", err)
	}
	return &token{
		alg:    h.Alg,
		x5u:    h.X5U,
		claims: claims,
		input:  []byte(parts[0] + "." + parts[1]),
		sig:    sig,
	}, nil
}

// verify 用 pub 验证令牌的签名。
func (t *token) verify(pub *ecdsa.PublicKey) error {
	if t.alg != "ES384" {
		return fmt.Errorf("不支持的令牌算法 %q", t.alg)
	}
	if len(t.sig) != 96 {
		return fmt.Errorf("%w: ES384 签名应为 96 字节，得到 %d 字节", ErrSignature, len(t.sig))
	}
	digest := sha512.Sum384(t.input)
	r := new(big.Int).SetBytes(t.sig[:48])
	s := new(big.Int).SetBytes(t.sig[48:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		return ErrSignature
	}
	return nil
}

// claimsVerified 验证签名并把负载解码到 v。
func (t *token) claimsVerified(pub *ecdsa.PublicKey, v any) error {
	if err := t.verify(pub); err != nil {
		return err
	}
	if err := json.Unmarshal(t.claims, v); err != nil {
		return fmt.Errorf("令牌负载不是预期的 JSON: %w", err)
	}
	return nil
}

// signToken 用 priv 签发一个 JWT。header 和 claims 会被依次序列化。
func signToken(priv *ecdsa.PrivateKey, header, claims any) (string, error) {
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	digest := sha512.Sum384([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 96)
	r.FillBytes(sig[:48])
	s.FillBytes(sig[48:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
