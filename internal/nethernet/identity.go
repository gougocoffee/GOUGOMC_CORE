package nethernet

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// serverIdentity 是本服务端在协商中使用的两把密钥：
//
//   - DTLS 密钥与自签证书：用于 WebRTC 的传输加密，证书的 SHA-256 指纹写进 SDP。
//   - 身份签名密钥：用来签 SDP 里的身份断言，证明这份 SDP 出自持有该密钥的一方。
//
// 两把密钥都保存在磁盘上，服务端重启后指纹不变，玩家不会每次都被提示服务器身份变了。
type serverIdentity struct {
	dtlsKey  *ecdsa.PrivateKey
	dtlsCert []byte // DER 编码的证书
	signKey  *ecdsa.PrivateKey
}

const (
	dtlsKeyFile   = "-dtls.pem"
	signKeyFile   = "-identity.pem"
	certValidFor  = 10 * 365 * 24 * time.Hour
	tokenValidFor = time.Minute
	signatureAlgo = "ES384"
)

// loadOrCreateServerIdentity 从 prefix 指定的位置读取身份，不存在时生成并保存：
//
//	<prefix>-dtls.pem      DTLS 密钥与证书
//	<prefix>-identity.pem  身份签名密钥
func loadOrCreateServerIdentity(prefix string, now time.Time) (*serverIdentity, error) {
	if prefix == "" {
		return nil, errors.New("身份文件路径前缀不能为空")
	}
	if err := os.MkdirAll(filepath.Dir(prefix), 0o700); err != nil {
		return nil, err
	}
	dtlsPath, signPath := prefix+dtlsKeyFile, prefix+signKeyFile
	if _, err := os.Stat(dtlsPath); errors.Is(err, os.ErrNotExist) {
		if err := generateDTLSFiles(dtlsPath, now); err != nil {
			return nil, fmt.Errorf("生成 %s: %w", dtlsPath, err)
		}
	} else if err != nil {
		return nil, err
	}
	if _, err := os.Stat(signPath); errors.Is(err, os.ErrNotExist) {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			return nil, err
		}
		if err := writePrivateKey(signPath, key); err != nil {
			return nil, fmt.Errorf("写入 %s: %w", signPath, err)
		}
	} else if err != nil {
		return nil, err
	}

	id := &serverIdentity{}
	dtlsBlocks, err := readPEMBlocks(dtlsPath)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", dtlsPath, err)
	}
	if keyDER, ok := dtlsBlocks["EC PRIVATE KEY"]; ok {
		id.dtlsKey, err = x509.ParseECPrivateKey(keyDER)
	} else {
		err = errors.New("缺少 DTLS 密钥")
	}
	if err != nil {
		return nil, fmt.Errorf("解析 %s: %w", dtlsPath, err)
	}
	der, ok := dtlsBlocks["CERTIFICATE"]
	if !ok {
		return nil, fmt.Errorf("%s 里缺少证书", dtlsPath)
	}
	id.dtlsCert = der
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("解析 %s 的证书: %w", dtlsPath, err)
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	switch {
	case !ok:
		return nil, fmt.Errorf("%s 的证书不是 ECDSA 证书", dtlsPath)
	case pub.X.Cmp(id.dtlsKey.X) != 0 || pub.Y.Cmp(id.dtlsKey.Y) != 0:
		return nil, fmt.Errorf("%s 的证书与密钥不匹配", dtlsPath)
	case cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil:
		// WebRTC 只认证书指纹，不涉及签发机构，所以这里直接核对证书自身的签名。
		return nil, fmt.Errorf("%s 的证书不是自签的", dtlsPath)
	case now.Before(cert.NotBefore) || now.After(cert.NotAfter):
		return nil, fmt.Errorf("%s 的证书已过期（有效期至 %s）", dtlsPath, cert.NotAfter.Format(time.DateOnly))
	}

	signBlocks, err := readPEMBlocks(signPath)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", signPath, err)
	}
	keyDER, ok := signBlocks["EC PRIVATE KEY"]
	if !ok {
		return nil, fmt.Errorf("%s 里没有身份签名密钥", signPath)
	}
	if id.signKey, err = x509.ParseECPrivateKey(keyDER); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", signPath, err)
	}
	if id.signKey.Curve != elliptic.P384() {
		return nil, fmt.Errorf("%s 的身份签名密钥必须是 P-384", signPath)
	}
	return id, nil
}

// generateDTLSFiles 生成一对新的 DTLS 密钥与自签证书并保存。
func generateDTLSFiles(path string, now time.Time) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(certValidFor),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	var b strings.Builder
	_ = pem.Encode(&b, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

func writePrivateKey(path string, key *ecdsa.PrivateKey) error {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	var b strings.Builder
	_ = pem.Encode(&b, &pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// readPEMBlocks 读出文件里全部 PEM 块，按类型归档（同类型只保留第一个）。
func readPEMBlocks(path string) (map[string][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blocks := make(map[string][]byte)
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return blocks, nil
		}
		if _, exists := blocks[block.Type]; !exists {
			blocks[block.Type] = block.Bytes
		}
	}
}

// fingerprint 返回 DTLS 证书的 SHA-256 指纹：大写十六进制、冒号分隔，与 SDP 里的写法一致。
func (id *serverIdentity) fingerprint() string {
	return colonHex(sha256.Sum256(id.dtlsCert))
}

func colonHex(sum [32]byte) string {
	const hexdigits = "0123456789ABCDEF"
	out := make([]byte, 0, len(sum)*3-1)
	for i, v := range sum {
		if i > 0 {
			out = append(out, ':')
		}
		out = append(out, hexdigits[v>>4], hexdigits[v&15])
	}
	return string(out)
}

// identityData 是 SDP 里 a=identity 的内容（整体再做一次标准 base64）。
type identityData struct {
	Assertion        identityAssertion `json:"assertion"`
	IdentityProvider identityProvider  `json:"idp"`
}

// identityAssertion 在 JSON 里是一个字符串，字符串内容才是下面的两个字段。
type identityAssertion struct {
	Fingerprints string `json:"fingerprints"`
	Token        string `json:"token"`
}

type plainAssertion struct {
	Fingerprints string `json:"fingerprints"`
	Token        string `json:"token"`
}

func (a identityAssertion) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(plainAssertion(a))
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(b))
}

func (a *identityAssertion) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	var p plainAssertion
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return err
	}
	*a = identityAssertion(p)
	return nil
}

type identityProvider struct {
	Domain   string `json:"domain"`
	Protocol string `json:"protocol"`
}

// joseHeader 是身份令牌与指纹断言共用的 JOSE 头。
type joseHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ,omitempty"`
	X5U string `json:"x5u,omitempty"`
}

// serverTokenClaims 是服务端身份令牌的声明。
type serverTokenClaims struct {
	Expires int64  `json:"exp"`
	Issued  int64  `json:"iat"`
	Key     webKey `json:"cpk"`
}

// webKey 是 EC 公钥的 JSON Web Key 表示。
type webKey struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// identityAttribute 生成 SDP 应答里的 a=identity 取值：对本端的 DTLS 指纹签名，并附上自签的身份令牌。
func (id *serverIdentity) identityAttribute(fingerprint string, now time.Time) (string, error) {
	signed, err := signFingerprints(id.signKey, fingerprint)
	if err != nil {
		return "", err
	}
	token, err := id.selfSignedToken(now)
	if err != nil {
		return "", err
	}
	data := identityData{
		Assertion:        identityAssertion{Fingerprints: signed, Token: token},
		IdentityProvider: identityProvider{Domain: "self", Protocol: "default"},
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// selfSignedToken 生成一分钟有效的自签身份令牌（ES384 的 JWT，公钥放在 cpk 声明里）。
func (id *serverIdentity) selfSignedToken(now time.Time) (string, error) {
	pubDER, err := x509.MarshalPKIXPublicKey(&id.signKey.PublicKey)
	if err != nil {
		return "", err
	}
	header, err := json.Marshal(joseHeader{Alg: signatureAlgo, Typ: "JWT", X5U: base64.StdEncoding.EncodeToString(pubDER)})
	if err != nil {
		return "", err
	}
	key, err := webKeyFor(&id.signKey.PublicKey)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(serverTokenClaims{Expires: now.Add(tokenValidFor).Unix(), Issued: now.Unix(), Key: key})
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	sig, err := signES384(id.signKey, []byte(signingInput))
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// fingerprintsPayload 是指纹断言的被签内容，格式与客户端一致。
func fingerprintsPayload(fingerprint string) []byte {
	return []byte(`{"fingerprint":[{"algorithm":"sha-256","digest":` + strconv.Quote(fingerprint) + `}]}`)
}

// jwsSigningInput 是 JWS 的签名输入：base64url(头) + "." + base64url(内容)。分离式签名也按这个算。
func jwsSigningInput(header string, payload []byte) []byte {
	return []byte(header + "." + base64.RawURLEncoding.EncodeToString(payload))
}

// signFingerprints 用身份密钥对 DTLS 指纹做分离式签名，返回「头..签名」三段。
func signFingerprints(key *ecdsa.PrivateKey, fingerprint string) (string, error) {
	header, err := json.Marshal(joseHeader{Alg: signatureAlgo})
	if err != nil {
		return "", err
	}
	encodedHeader := base64.RawURLEncoding.EncodeToString(header)
	sig, err := signES384(key, jwsSigningInput(encodedHeader, fingerprintsPayload(fingerprint)))
	if err != nil {
		return "", err
	}
	return encodedHeader + ".." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// signES384 用 P-384 密钥签名，输出 JOSE 要求的 r‖s 定长拼接。
func signES384(key *ecdsa.PrivateKey, payload []byte) ([]byte, error) {
	digest := sha512.Sum384(payload)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err
	}
	size := (key.Curve.Params().BitSize + 7) / 8
	sig := make([]byte, 2*size)
	r.FillBytes(sig[:size])
	s.FillBytes(sig[size:])
	return sig, nil
}

func webKeyFor(pub *ecdsa.PublicKey) (webKey, error) {
	size := (pub.Curve.Params().BitSize + 7) / 8
	x, y := make([]byte, size), make([]byte, size)
	pub.X.FillBytes(x)
	pub.Y.FillBytes(y)
	return webKey{Kty: "EC", Crv: pub.Curve.Params().Name, X: base64.RawURLEncoding.EncodeToString(x), Y: base64.RawURLEncoding.EncodeToString(y)}, nil
}

// clientIdentity 是从客户端身份断言里读出的信息。
type clientIdentity struct {
	Token     string // 客户端的身份令牌原文，游戏协议层可以再用它核对登录包里的公钥
	PublicKey *ecdsa.PublicKey
}

// verifyClientIdentity 校验提议里的 a=identity：
//
//   - 结构完整，身份提供方协议为 default；
//   - 令牌未过期，并从中取出 cpk 公钥；
//   - 指纹断言确实由该公钥签署，且签的就是这份提议里的 DTLS 指纹。
//
// 令牌本身由微软的授权服务签发，这里不验它的签名：和参考实现的默认行为一样，
// 交给游戏协议层在登录包里核对同一把公钥。断言经过改动、指纹对不上都会报错。
func verifyClientIdentity(encoded []byte, fingerprint string, now time.Time) (clientIdentity, error) {
	var c clientIdentity
	raw, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		return c, fmt.Errorf("身份不是合法的 base64: %w", err)
	}
	var data identityData
	if err := json.Unmarshal(raw, &data); err != nil {
		return c, fmt.Errorf("身份格式错误: %w", err)
	}
	if data.IdentityProvider.Protocol != "default" || data.Assertion.Token == "" || data.Assertion.Fingerprints == "" {
		return c, errors.New("身份内容不完整")
	}
	pub, err := tokenPublicKey(data.Assertion.Token, now)
	if err != nil {
		return c, err
	}
	detached := strings.Split(data.Assertion.Fingerprints, ".")
	if len(detached) != 3 || detached[1] != "" {
		return c, errors.New("指纹断言不是分离式签名的三段格式")
	}
	var h joseHeader
	header, err := base64.RawURLEncoding.DecodeString(detached[0])
	if err = json.Unmarshal(header, &h); err == nil && h.Alg != signatureAlgo {
		err = fmt.Errorf("指纹断言的算法是 %q，只支持 %s", h.Alg, signatureAlgo)
	}
	if err != nil {
		return c, fmt.Errorf("指纹断言的头无效: %w", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(detached[2])
	if err != nil {
		return c, fmt.Errorf("指纹断言的签名不是合法的 base64: %w", err)
	}
	size := (pub.Curve.Params().BitSize + 7) / 8
	if len(sig) != 2*size {
		return c, fmt.Errorf("指纹断言的签名长度 %d，期望 %d", len(sig), 2*size)
	}
	r, s := new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:])
	digest := sha512.Sum384(jwsSigningInput(detached[0], fingerprintsPayload(fingerprint)))
	if !ecdsa.Verify(pub, digest[:], r, s) {
		return c, errors.New("指纹断言的签名与提议里的 DTLS 指纹不匹配")
	}
	c.Token, c.PublicKey = data.Assertion.Token, pub
	return c, nil
}

// tokenPublicKey 解析身份令牌（不验签），检查有效期，并取出 cpk 声明里的 EC 公钥。
func tokenPublicKey(token string, now time.Time) (*ecdsa.PublicKey, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("身份令牌不是三段式 JWT")
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("身份令牌的头不是合法的 base64: %w", err)
	}
	var h joseHeader
	if err := json.Unmarshal(headerJSON, &h); err != nil || h.Alg == "" {
		return nil, fmt.Errorf("身份令牌的头无效")
	}
	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("身份令牌的声明不是合法的 base64: %w", err)
	}
	var claims struct {
		Expires *int64          `json:"exp"`
		Key     json.RawMessage `json:"cpk"`
	}
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		return nil, fmt.Errorf("身份令牌的声明无效: %w", err)
	}
	if claims.Expires != nil && now.Unix() >= *claims.Expires {
		return nil, errors.New("身份令牌已过期")
	}
	pub, err := parseClientKey(claims.Key)
	if err != nil {
		return nil, err
	}
	return pub, nil
}

// parseClientKey 解析 cpk 声明：新式写法是 JSON Web Key 对象，旧式写法是 base64 编码的 PKIX 字符串。
func parseClientKey(raw json.RawMessage) (*ecdsa.PublicKey, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return nil, errors.New("身份令牌里没有 cpk 公钥")
	}
	var pub any
	switch raw[0] {
	case '{':
		var k webKey
		if err := json.Unmarshal(raw, &k); err != nil {
			return nil, fmt.Errorf("cpk 不是合法的 JSON Web Key: %w", err)
		}
		if k.Kty != "EC" {
			return nil, fmt.Errorf("不支持的 cpk 密钥类型 %q", k.Kty)
		}
		curve := curveByName(k.Crv)
		if curve == nil {
			return nil, fmt.Errorf("不支持的 cpk 曲线 %q", k.Crv)
		}
		size := (curve.Params().BitSize + 7) / 8
		x, ex := base64.RawURLEncoding.DecodeString(k.X)
		y, ey := base64.RawURLEncoding.DecodeString(k.Y)
		if ex != nil || ey != nil || len(y) != size || len(x) != size {
			return nil, errors.New("cpk 的坐标无效")
		}
		pub = &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("cpk 不是合法的字符串: %w", err)
		}
		der, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("cpk 不是合法的 base64: %w", err)
		}
		if pub, err = x509.ParsePKIXPublicKey(der); err != nil {
			return nil, fmt.Errorf("cpk 不是合法的 PKIX 公钥: %w", err)
		}
	default:
		return nil, errors.New("cpk 应为 JSON Web Key 对象或 base64 字符串")
	}
	key, ok := pub.(*ecdsa.PublicKey)
	if !ok || key.X == nil || key.Y == nil || !key.Curve.IsOnCurve(key.X, key.Y) {
		return nil, fmt.Errorf("cpk 不是有效的 EC 公钥（实际类型 %T）", pub)
	}
	return key, nil
}

func curveByName(name string) elliptic.Curve {
	switch name {
	case elliptic.P256().Params().Name:
		return elliptic.P256()
	case elliptic.P384().Params().Name:
		return elliptic.P384()
	case elliptic.P521().Params().Name:
		return elliptic.P521()
	}
	return nil
}
