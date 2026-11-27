package nethernet

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServerIdentityPersistsAcrossReloads(t *testing.T) {
	dir := t.TempDir()
	prefix := filepath.Join(dir, "id")
	now := time.Unix(1800000000, 0)

	id, err := loadOrCreateServerIdentity(prefix, now)
	if err != nil {
		t.Fatalf("首次加载: %v", err)
	}
	if len(id.dtlsCert) == 0 || id.dtlsKey == nil || id.signKey == nil {
		t.Fatal("身份不完整")
	}
	if id.signKey.Curve != elliptic.P384() {
		t.Errorf("签名密钥曲线 = %v，期望 P-384", id.signKey.Curve)
	}
	// 指纹就是证书 DER 的 SHA-256，按大写冒号格式写出；这里按定义独立拼一遍。
	sum := sha256.Sum256(id.dtlsCert)
	want := strings.ToUpper(hex.EncodeToString(sum[:]))
	var sb strings.Builder
	for i := 0; i < len(want); i += 2 {
		if i > 0 {
			sb.WriteByte(':')
		}
		sb.WriteString(want[i : i+2])
	}
	if got := id.fingerprint(); got != sb.String() {
		t.Errorf("指纹 = %s\n期望  %s", got, sb.String())
	}
	for _, f := range []string{prefix + dtlsKeyFile, prefix + signKeyFile} {
		info, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s 权限 = %v，密钥文件应仅本人可读写", f, info.Mode().Perm())
		}
	}

	again, err := loadOrCreateServerIdentity(prefix, now)
	if err != nil {
		t.Fatalf("再次加载: %v", err)
	}
	if again.fingerprint() != id.fingerprint() || again.signKey.D.Cmp(id.signKey.D) != 0 {
		t.Errorf("重新加载后身份发生了变化")
	}
}

func TestServerIdentityRejectsMismatchedCertificate(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "id")
	id, err := loadOrCreateServerIdentity(prefix, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// 用另一把密钥签一张证书顶替原来的证书，密钥与证书不再对应。
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}, &x509.Certificate{}, &other.PublicKey, other)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(id.dtlsKey)
	if err := os.WriteFile(prefix+dtlsKeyFile, []byte(encodePEM("EC PRIVATE KEY", keyDER)+encodePEM("CERTIFICATE", der)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateServerIdentity(prefix, time.Now()); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Errorf("证书与密钥不匹配时应报错，得到 %v", err)
	}
	_ = id
}

func encodePEM(typ string, der []byte) string {
	enc := base64.StdEncoding.EncodeToString(der)
	var sb strings.Builder
	sb.WriteString("-----BEGIN " + typ + "-----\n")
	for len(enc) > 64 {
		sb.WriteString(enc[:64])
		sb.WriteByte('\n')
		enc = enc[64:]
	}
	if enc != "" {
		sb.WriteString(enc)
		sb.WriteByte('\n')
	}
	sb.WriteString("-----END " + typ + "-----\n")
	return sb.String()
}

func decodeB64URL(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestServerIdentityAttributeIsSelfConsistent 检查应答里的身份：令牌能被 cpk 公钥验签，
// 指纹断言能被同一把公钥验签，并且结构与客户端发来的一致。
func TestServerIdentityAttributeIsSelfConsistent(t *testing.T) {
	id, err := loadOrCreateServerIdentity(filepath.Join(t.TempDir(), "id"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1800000000, 0)
	const fp = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"
	attr, err := id.identityAttribute(fp, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(attr)
	if err != nil {
		t.Fatal(err)
	}
	var data identityData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("a=identity 应为合法 JSON: %v", err)
	}
	if data.IdentityProvider != (identityProvider{Domain: "self", Protocol: "default"}) {
		t.Errorf("身份提供方 = %+v", data.IdentityProvider)
	}
	parts := strings.Split(data.Assertion.Token, ".")
	if len(parts) != 3 {
		t.Fatalf("令牌段数 = %d", len(parts))
	}
	var header joseHeader
	if err := json.Unmarshal(decodeB64URL(t, parts[0]), &header); err != nil || header.Alg != "ES384" {
		t.Fatalf("令牌头 = %s（%v）", parts[0], err)
	}
	var claims struct {
		Expires int64           `json:"exp"`
		Issued  int64           `json:"iat"`
		Key     json.RawMessage `json:"cpk"`
	}
	if err := json.Unmarshal(decodeB64URL(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Expires != now.Add(tokenValidFor).Unix() || claims.Issued != now.Unix() {
		t.Errorf("令牌有效期: exp=%d iat=%d", claims.Expires, claims.Issued)
	}
	pub, err := parseClientKey(claims.Key)
	if err != nil {
		t.Fatalf("解析 cpk: %v", err)
	}
	if pub.X.Cmp(id.signKey.X) != 0 {
		t.Fatal("cpk 不是签名密钥对应的公钥")
	}
	sig := decodeB64URL(t, parts[2])
	if len(sig) != 96 {
		t.Fatalf("令牌签名长度 = %d，期望 96", len(sig))
	}
	digest := sha512.Sum384([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])) {
		t.Error("令牌签名无法用 cpk 公钥验证")
	}

	detached := strings.Split(data.Assertion.Fingerprints, ".")
	if len(detached) != 3 || detached[1] != "" {
		t.Fatalf("指纹断言应为「头..签名」: %q", data.Assertion.Fingerprints)
	}
	if string(decodeB64URL(t, detached[0])) != `{"alg":"ES384"}` {
		t.Errorf("指纹断言头 = %s", decodeB64URL(t, detached[0]))
	}
	fsig := decodeB64URL(t, detached[2])
	fdigest := sha512.Sum384(jwsSigningInput(detached[0], fingerprintsPayload(fp)))
	if !ecdsa.Verify(pub, fdigest[:], new(big.Int).SetBytes(fsig[:48]), new(big.Int).SetBytes(fsig[48:])) {
		t.Error("指纹断言签名无法验证")
	}
	if string(fingerprintsPayload(fp)) != `{"fingerprint":[{"algorithm":"sha-256","digest":"`+fp+`"}]}` {
		t.Errorf("被签内容 = %s", fingerprintsPayload(fp))
	}
}

// TestFingerprintSignatureVerifiedByOpenSSL 用 OpenSSL 作为独立实现验证指纹断言的签名。
// 机器上没有 openssl 时跳过。
func TestFingerprintSignatureVerifiedByOpenSSL(t *testing.T) {
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("没有 openssl")
	}
	id, err := loadOrCreateServerIdentity(filepath.Join(t.TempDir(), "id"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const fp = "11:22:33"
	signed, err := signFingerprints(id.signKey, fp)
	if err != nil {
		t.Fatal(err)
	}
	detached := strings.Split(signed, ".")
	sig := decodeB64URL(t, detached[2])
	pubDER, _ := x509.MarshalPKIXPublicKey(&id.signKey.PublicKey)
	dir := t.TempDir()
	sigPath, inPath, keyPath := filepath.Join(dir, "sig"), filepath.Join(dir, "in"), filepath.Join(dir, "pub.pem")
	// OpenSSL 要 DER 编码的 ECDSA 签名，这里从 r‖s 手工转一下。
	r, s2 := new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])
	der, _ := asn1.Marshal(struct{ R, S *big.Int }{r, s2})
	_ = os.WriteFile(sigPath, der, 0o600)
	_ = os.WriteFile(inPath, jwsSigningInput(detached[0], fingerprintsPayload(fp)), 0o600)
	_ = os.WriteFile(keyPath, []byte(encodePEM("PUBLIC KEY", pubDER)), 0o600)
	out, err := exec.Command(openssl, "dgst", "-sha384", "-verify", keyPath, "-signature", sigPath, inPath).CombinedOutput()
	if err != nil {
		t.Fatalf("OpenSSL 未通过: %v\n%s", err, out)
	}
}

// buildClientIdentity 造一份与客户端结构相同的身份断言。
func buildClientIdentity(t *testing.T, key *ecdsa.PrivateKey, fingerprint string, cpkStyle string, expires time.Time) ([]byte, string) {
	t.Helper()
	pubDER, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	var cpk any
	if cpkStyle == "jwk" {
		k, _ := webKeyFor(&key.PublicKey)
		cpk = k
	} else {
		cpk = base64.StdEncoding.EncodeToString(pubDER)
	}
	claims, _ := json.Marshal(map[string]any{"sub": "1", "xname": "测试", "exp": expires.Unix(), "cpk": cpk})
	header, _ := json.Marshal(joseHeader{Alg: "RS256", Typ: "JWT"})
	token := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims) + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 256))
	signed, err := signFingerprints(key, fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(identityData{
		Assertion:        identityAssertion{Fingerprints: signed, Token: token},
		IdentityProvider: identityProvider{Domain: "https://authorization.example/", Protocol: "default"},
	})
	return []byte(base64.StdEncoding.EncodeToString(data)), token
}

func TestVerifyClientIdentity(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	const fp = "AA:BB:CC"
	now := time.Unix(1800000000, 0)
	for _, style := range []string{"jwk", "pkix"} {
		encoded, token := buildClientIdentity(t, key, fp, style, now.Add(time.Hour))
		got, err := verifyClientIdentity(encoded, fp, now)
		if err != nil {
			t.Fatalf("%s: 校验失败: %v", style, err)
		}
		if got.Token != token || got.PublicKey.X.Cmp(key.X) != 0 {
			t.Errorf("%s: 返回的身份不对", style)
		}
	}
	encoded, _ := buildClientIdentity(t, key, fp, "jwk", now.Add(time.Hour))
	other, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	cases := map[string]struct {
		encoded []byte
		fp      string
		now     time.Time
	}{
		"不是 base64":    {[]byte("%%%"), fp, now},
		"不是 JSON":      {[]byte(base64.StdEncoding.EncodeToString([]byte("hello"))), fp, now},
		"提议指纹被改动":      {encoded, "AA:BB:CD", now},
		"令牌过期":         {mustBuild(t, key, fp, now.Add(-time.Minute)), fp, now},
		"用了别人的指纹":      {mustBuild(t, other, "11:22:33", now.Add(time.Hour)), fp, now},
		"协议不是 default": {withProtocol(t, encoded, "other"), fp, now},
		"断言签名被改动":      {withTamperedSignature(t, encoded), fp, now},
	}
	for name, c := range cases {
		if _, err := verifyClientIdentity(c.encoded, c.fp, c.now); err == nil {
			t.Errorf("%s: 应当报错", name)
		}
	}
	// 没有身份的匿名提议由调用方决定是否接受，这里只确认空内容会报错。
	if _, err := verifyClientIdentity(nil, fp, now); err == nil {
		t.Error("空身份应当报错")
	}
}

func mustBuild(t *testing.T, key *ecdsa.PrivateKey, fp string, exp time.Time) []byte {
	encoded, _ := buildClientIdentity(t, key, fp, "jwk", exp)
	return encoded
}

func withProtocol(t *testing.T, encoded []byte, protocol string) []byte {
	raw, _ := base64.StdEncoding.DecodeString(string(encoded))
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["idp"] = map[string]string{"domain": "x", "protocol": protocol}
	b, _ := json.Marshal(m)
	return []byte(base64.StdEncoding.EncodeToString(b))
}

func withTamperedSignature(t *testing.T, encoded []byte) []byte {
	raw, _ := base64.StdEncoding.DecodeString(string(encoded))
	var data identityData
	_ = json.Unmarshal(raw, &data)
	parts := strings.Split(data.Assertion.Fingerprints, ".")
	sig := decodeB64URL(t, parts[2])
	sig[10] ^= 0x01
	parts[2] = base64.RawURLEncoding.EncodeToString(sig)
	data.Assertion.Fingerprints = strings.Join(parts, ".")
	b, _ := json.Marshal(data)
	return []byte(base64.StdEncoding.EncodeToString(b))
}
