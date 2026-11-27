package nethernet

import (
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"hash"
)

// TLS 1.2 的伪随机函数（RFC 5246 第 5 节）。AES_128_GCM_SHA256 套件的 PRF 以 SHA-256 为基础。
const (
	prfMasterLen    = 48                         // 主密钥长度
	prfVerifyLen    = 12                         // Finished 校验数据长度
	keyExpansionLen = 2*aeadKeyLen + 2*aeadIVLen // 密钥块：双方各一把密钥、各一个隐式盐
)

// hmacSHA256 返回 HMAC-SHA256(secret, data‖…)。
func hmacSHA256(secret []byte, data ...[]byte) []byte {
	mac := hmac.New(sha256.New, secret)
	for _, d := range data {
		mac.Write(d)
	}
	return mac.Sum(nil)
}

// psha256 是 P_SHA256：以 label‖seed 为种子，输出 n 字节。
func psha256(secret []byte, label string, seed []byte, n int) []byte {
	seed0 := append([]byte(label), seed...)
	a := hmacSHA256(secret, seed0)
	out := make([]byte, 0, n+len(a))
	for len(out) < n {
		out = append(out, hmacSHA256(secret, a, seed0)...)
		a = hmacSHA256(secret, a)
	}
	return out[:n]
}

// deriveMasterSecret 导出主密钥。带扩展主密钥（RFC 7627）时种子是握手哈希，否则是双方的随机数。
func deriveMasterSecret(preMaster []byte, extended bool, sessionHash []byte, clientRandom, serverRandom [32]byte) []byte {
	if extended {
		return psha256(preMaster, "extended master secret", sessionHash, prfMasterLen)
	}
	seed := append(append(make([]byte, 0, 64), clientRandom[:]...), serverRandom[:]...)
	return psha256(preMaster, "master secret", seed, prfMasterLen)
}

// finishedVerifyData 是 Finished 里的校验数据：PRF(主密钥, 标签, Hash(握手消息)) 的前 12 字节。
func finishedVerifyData(master []byte, label string, transcript []byte) []byte {
	sum := sha256.Sum256(transcript)
	return psha256(master, label, sum[:], prfVerifyLen)
}

func newHandshakeHash() hash.Hash { return sha256.New() }

// ecdsaSign 用私钥对哈希签名，返回 DER 编码的序列。
func ecdsaSign(key *ecdsa.PrivateKey, digest []byte) ([]byte, error) {
	return ecdsa.SignASN1(rand.Reader, key, digest)
}
