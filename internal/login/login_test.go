package login

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"testing"
	"time"
)

// 以下基准由 OpenSSL 独立生成：两条 secp384r1 密钥，服务端私钥标量 serverD，
// 共享密钥 sharedHex，会话密钥 keyHex = SHA-256(盐 000102…0f || 共享密钥)，
// 以及 OpenSSL 用服务端私钥对 signingInput 打出的 ES384 签名 sigRaw。
const (
	serverD     = "6e5df096b32604bb99c407dc249c469241bb6efa35ff63ccfafee7bbd042b9f4042b24ea2417daa79172da1fdf434d7e"
	serverPub   = "MHYwEAYHKoZIzj0CAQYFK4EEACIDYgAER6ZRVsa/8hSlHfNciV7iF9ZvLjMOFAW2CP9OuskXgmuw7v2XLVS806HfojmUCEim9cAVPZmuR9V3nN9SuT8+tQYApaB3lgxewPlZJ1byH/d04Eg9toE9oWEJixFtbZLq"
	clientPub   = "MHYwEAYHKoZIzj0CAQYFK4EEACIDYgAEP5NLMpgzFWoQDzfYFT26ozzOsocCHLcMfjBnhmgmqno5OvjSHgf7Z4x4eZUUrfFvE+mQIKIaIFUZcOguW4IfGzO1t7swJylSJhxsVHv8cypQJIEN0ZKTxeJfu8ZbVEgx"
	keyHex      = "3fcf83375ebf9e60fda1928c13b66b97f749a006d8497f3050552e45a6245e4f"
	sigRaw      = "122845cbe24379c314a7821d1d6d1b39c5f424d1e4d3c2e31ea23417624205bda6d94caf988778508de00a54e416a124e97904141f553d3e0ba05a91c0caa9ea7d701d22d24776d8f8331b66cbe41f2adbba968039e320577bbd1410d3b21bbb"
	signingHead = "eyJhbGciOiJFUzM4NCIsIng1dSI6Ik1IWXdFQVlIS29aSXpqMENBUVlGSzRFRUFDSURZZ0FFUjZaUlZzYS84aFNsSGZOY2lWN2lGOVp2TGpNT0ZBVzJDUDlPdXNrWGdtdXc3djJYTFZTODA2SGZvam1VQ0VpbTljQVZQWm11UjlWM25OOVN1VDgrdFFZQXBhQjNsZ3hld1BsWkoxYnlIL2QwNEVnOXRvRTlvV0VKaXhGdGJaTHEifQ"
	signingBody = "eyJzYWx0IjoiQUFFQ0F3UUZCZ2NJQ1FvTERBME9EeCJ9"
)

var now = time.Unix(1_800_000_000, 0)

func TestSharedKeyMatchesOpenSSL(t *testing.T) {
	salt, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	client, err := parsePublicKey(clientPub)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sharedKey(salt, keyFromD(serverD), client)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(key[:]); got != keyHex {
		t.Fatalf("会话密钥 = %s，OpenSSL 的结果是 %s", got, keyHex)
	}
}

func TestVerifyOpenSSLSignature(t *testing.T) {
	pub, err := parsePublicKey(serverPub)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := parseToken(signingHead + "." + signingBody + "." + base64.RawURLEncoding.EncodeToString(fromHex(sigRaw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := tok.verify(pub); err != nil {
		t.Fatalf("OpenSSL 的签名应当通过验证: %v", err)
	}
	var claims struct {
		Salt string `json:"salt"`
	}
	if err := tok.claimsVerified(pub, &claims); err != nil || claims.Salt != "AAECAwQFBgcICQoLDA0ODx" {
		t.Fatalf("负载 = %+v, %v", claims, err)
	}
	wrong, _ := parsePublicKey(clientPub)
	if err := tok.verify(wrong); !errors.Is(err, ErrSignature) {
		t.Fatalf("用别的公钥验证应报签名无效，得到 %v", err)
	}
	// 把盐改掉再沿用原签名。
	tampered := signingHead + "." + base64.RawURLEncoding.EncodeToString([]byte("{\"salt\":\"AAECAwQFBgcICQoLDA0ODw\"}")) + "." + base64.RawURLEncoding.EncodeToString(fromHex(sigRaw))
	bad, err := parseToken(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if err := bad.verify(pub); !errors.Is(err, ErrSignature) {
		t.Fatal("改动负载后签名应当失效")
	}
}

func TestHandshakeToken(t *testing.T) {
	h, err := NewHandshake()
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.Token()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := parseToken(s)
	if err != nil {
		t.Fatal(err)
	}
	if tok.x5u != h.x5u {
		t.Fatalf("x5u = %q，期望 %q", tok.x5u, h.x5u)
	}
	if err := tok.verify(&h.priv.PublicKey); err != nil {
		t.Fatalf("自己签发的令牌验证失败: %v", err)
	}
	var claims struct {
		Salt string `json:"salt"`
	}
	_ = json.Unmarshal(tok.claims, &claims)
	salt, err := base64.RawStdEncoding.DecodeString(claims.Salt)
	if err != nil || !bytes.Equal(salt, h.salt[:]) {
		t.Fatalf("盐 = %x, %v", salt, err)
	}
	client, _ := parsePublicKey(clientPub)
	if _, err := h.Key(client); err != nil {
		t.Fatal(err)
	}
}

// 离线登录：一段自签的证书链，加上由同一把密钥签名的客户端数据。
func TestParseOfflineChain(t *testing.T) {
	key, pub := newKey()
	id := "0d2a2659-e3bd-3862-b7d5-5a0a97efaa17"
	res, err := Parse(buildRequest(t, map[string]any{
		"chain": []string{chainToken(t, key, map[string]any{
			"exp": now.Unix() + 3600, "nbf": now.Unix() - 3600,
			"extraData":         map[string]any{"displayName": "苟豆", "identity": id},
			"identityPublicKey": pub,
		})},
	}, key, ClientData{ServerAddress: "127.0.0.1:19132", DeviceOS: 7, GameVersion: "1.26.60"}), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Identity.DisplayName != "苟豆" || res.Identity.UUID != id || res.Identity.XUID != "" || res.Identity.Authenticated || res.Identity.Unverified {
		t.Fatalf("身份 = %+v", res.Identity)
	}
	if res.Client.ServerAddress != "127.0.0.1:19132" || res.Client.DeviceOS != 7 || res.Client.GameVersion != "1.26.60" {
		t.Fatalf("客户端数据 = %+v", res.Client)
	}
	if !res.PublicKey.Equal(key.Public()) {
		t.Fatal("身份公钥应当是客户端的公钥")
	}
}

// 三段链但链首不是 Mojang 签发：带 XUID 的必须拒绝，不带的按离线处理。
func TestParseUntrustedThreeLinkChain(t *testing.T) {
	root, _ := newKey()
	auth, authPub := newKey()
	client, clientPub := newKey()

	link := func(signer *ecdsa.PrivateKey, claims map[string]any) string {
		return signClaims(t, signer, claims)
	}
	make := func(xuid string) []byte {
		return buildRequest(t, map[string]any{"chain": []string{
			link(root, map[string]any{"exp": now.Unix() + 3600, "identityPublicKey": authPub, "certificateAuthority": true}),
			link(auth, map[string]any{"exp": now.Unix() + 3600, "iss": "Mojang", "identityPublicKey": clientPub}),
			link(client, map[string]any{"exp": now.Unix() + 3600, "iss": "Mojang",
				"extraData":         map[string]any{"XUID": xuid, "displayName": "Steve", "identity": "0d2a2659-e3bd-3862-b7d5-5a0a97efaa17"},
				"identityPublicKey": clientPub}),
		}}, client, ClientData{ServerAddress: "x"})
	}
	if _, err := Parse(make("2535405"), now); err == nil {
		t.Fatal("非 Mojang 签发的链不应被当作 Xbox Live 登录")
	}
	res, err := Parse(make(""), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Identity.Authenticated || res.Identity.DisplayName != "Steve" {
		t.Fatalf("身份 = %+v", res.Identity)
	}
}

func TestParseTokenFormat(t *testing.T) {
	key, pub := newKey()
	tok := signClaims(t, key, map[string]any{
		"exp": now.Unix() + 3600, "ipt": "PlayFab", "mid": "entity1", "tid": "20CA2",
		"cpk": pub, "xid": "2535405", "xname": "Steve",
	})
	res, err := Parse(buildRequest(t, map[string]any{
		"Certificate":        "{\"chain\":[\"\"]}",
		"AuthenticationType": 2,
		"Token":              tok,
	}, key, ClientData{ServerAddress: "gougomc.example"}), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Identity.XUID != "2535405" || res.Identity.DisplayName != "Steve" || !res.Identity.Unverified || res.Identity.Authenticated {
		t.Fatalf("身份 = %+v", res.Identity)
	}
	// 期望值由 Python 的 hashlib 独立算出。
	if res.Identity.UUID != "0d2a2659-e3bd-3862-b7d5-5a0a97efaa17" {
		t.Fatalf("UUID = %s", res.Identity.UUID)
	}
}

func TestParseRejects(t *testing.T) {
	key, pub := newKey()
	expired := chainToken(t, key, map[string]any{"exp": now.Unix() - 1, "extraData": map[string]any{"displayName": "A"}, "identityPublicKey": pub})
	other, otherPub := newKey()
	mismatch := chainToken(t, key, map[string]any{"exp": now.Unix() + 3600, "extraData": map[string]any{"displayName": "A"}, "identityPublicKey": otherPub})
	badName := chainToken(t, key, map[string]any{"exp": now.Unix() + 3600, "extraData": map[string]any{"displayName": ""}, "identityPublicKey": pub})
	cases := map[string][]byte{
		"已过期":    buildRequest(t, map[string]any{"chain": []string{expired}}, key, ClientData{}),
		"链与公钥不符": buildRequest(t, map[string]any{"chain": []string{mismatch}}, key, ClientData{}),
		"玩家名为空":  buildRequest(t, map[string]any{"chain": []string{badName}}, key, ClientData{}),
		"链长度为 2": buildRequest(t, map[string]any{"chain": []string{expired, expired}}, key, ClientData{}),
		"链为空":    buildRequest(t, map[string]any{"chain": []string{}}, key, ClientData{}),
		"访客登录":   buildRequest(t, map[string]any{"chain": []string{expired}, "AuthenticationType": 1}, key, ClientData{}),
		"太短":     []byte{1, 2, 3},
		"长度越界":   []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0},
	}
	for name, req := range cases {
		if _, err := Parse(req, now); err == nil {
			t.Errorf("%s: 期望报错", name)
		}
	}
	// 客户端数据令牌换了签名者。
	good := chainToken(t, key, map[string]any{"exp": now.Unix() + 3600, "extraData": map[string]any{"displayName": "A"}, "identityPublicKey": pub})
	forged := signClaims(t, other, map[string]any{"ServerAddress": "x"})
	body, _ := json.Marshal(map[string]any{"chain": []string{good}})
	req := make([]byte, 0, len(body)+8+len(forged))
	req = binary.LittleEndian.AppendUint32(req, uint32(len(body)))
	req = append(req, body...)
	req = binary.LittleEndian.AppendUint32(req, uint32(len(forged)))
	req = append(req, forged...)
	if _, err := Parse(req, now); err == nil {
		t.Error("客户端数据被他人签名时应当拒绝")
	}
}

// newKey 生成一把新的 P-384 密钥，并返回它和协议里使用的 base64 公钥。
func newKey() (*ecdsa.PrivateKey, string) {
	h, err := NewHandshake()
	if err != nil {
		panic(err)
	}
	return h.priv, h.x5u
}

func keyFromD(d string) *ecdsa.PrivateKey {
	k, _ := new(big.Int).SetString(d, 16)
	curve := elliptic.P384()
	x, y := curve.ScalarBaseMult(k.Bytes())
	return &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y}, D: k}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	X5U string `json:"x5u"`
}

func signClaims(t *testing.T, key *ecdsa.PrivateKey, claims any) string {
	t.Helper()
	pub, err := marshalPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	s, err := signToken(key, jwtHeader{"ES384", pub}, claims)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// chainToken 签发证书链里的一段。
func chainToken(t *testing.T, key *ecdsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	return signClaims(t, key, claims)
}

// buildRequest 组装登录请求：证书段 JSON，加上由 key 签名的客户端数据。
func buildRequest(t *testing.T, cert map[string]any, key *ecdsa.PrivateKey, data ClientData) []byte {
	t.Helper()
	body, err := json.Marshal(cert)
	if err != nil {
		t.Fatal(err)
	}
	raw := signClaims(t, key, data)
	req := make([]byte, 0, len(body)+len(raw)+8)
	req = binary.LittleEndian.AppendUint32(req, uint32(len(body)))
	req = append(req, body...)
	req = binary.LittleEndian.AppendUint32(req, uint32(len(raw)))
	return append(req, raw...)
}

func fromHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
