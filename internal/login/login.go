// Package login 解析基岩版客户端的登录请求，并生成服务端加密握手所需的材料。
package login

import (
	"crypto/ecdsa"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
	"unicode"
)

// mojangPublicKey 是 Mojang 用来签发身份证书链的公钥。链首由它签发即表示玩家登录了 Xbox Live。
const mojangPublicKey = `MHYwEAYHKoZIzj0CAQYFK4EEACIDYgAECRXueJeTDqNRRgJi/vlRufByu/2G0i2Ebt6YMar5QX/R0DIIyrJMcUpruK4QveTfJSTp3Shlq4Gk34cD/4GUWwkv0DVuzeuB+tXija7HBxii03NHDbPAD0AKnLr2wdAp`

// mojangKey 是解析后的 Mojang 公钥。
var mojangKey = func() *ecdsa.PublicKey {
	key, _ := parsePublicKey(mojangPublicKey)
	return key
}()

// ErrGuest 表示客户端以访客身份登录，这类登录无法建立身份。
var ErrGuest = errors.New("不支持访客登录")

// Identity 是由登录证书链给出的玩家身份。它不是客户端可以随意填写的字段。
type Identity struct {
	XUID        string
	UUID        string
	DisplayName string
	TitleID     string

	// Authenticated 表示证书链由 Mojang 公钥签发，即玩家登录了 Xbox Live。
	Authenticated bool
	// Unverified 表示使用新式令牌登录，但其签发方尚未验证（服务端暂不校验在线身份）。
	Unverified bool
}

// ClientData 是客户端在登录请求末尾自报的信息，可以被客户端随意修改。
type ClientData struct {
	ServerAddress   string `json:"ServerAddress"`
	DeviceOS        int32  `json:"DeviceOS"`
	DeviceID        string `json:"DeviceId"`
	GameVersion     string `json:"GameVersion"`
	LanguageCode    string `json:"LanguageCode"`
	PlatformType    int32  `json:"PlatformType"`
	SelfSignedID    string `json:"SelfSignedId"`
	ClientRandomID  int64  `json:"ClientRandomId"`
	GUIProfile      int32  `json:"UIProfile"`
	GUIScale        int32  `json:"GuiScale"`
	TenantID        string `json:"TenantId"`
	PlayFabID       string `json:"PlayFabId"`
	CompatibleGen   bool   `json:"CompatibleWithClientSideChunkGen"`
	MaxViewDistance int32  `json:"MaxViewDistance"`
}

// Result 是解析登录请求得到的结果。
type Result struct {
	Identity  Identity
	Client    ClientData
	PublicKey *ecdsa.PublicKey // 客户端的身份公钥，用于加密握手
}

// envelope 是登录请求第一段的 JSON 外壳。旧式只有 chain，新式多出 Certificate、AuthenticationType 与 Token。
type envelope struct {
	Chain              []string `json:"chain"`
	Certificate        string   `json:"Certificate"`
	AuthenticationType *int     `json:"AuthenticationType"`
	Token              string   `json:"Token"`
}

// timeClaims 是所有令牌都带的时间字段，单位是 Unix 秒。
type timeClaims struct {
	Expiry    *float64 `json:"exp"`
	NotBefore *float64 `json:"nbf"`
	Issuer    string   `json:"iss"`
}

// validAt 检查时间字段。缺省的字段不检查。
func (c timeClaims) validAt(now time.Time) error {
	if c.NotBefore != nil && float64(now.Unix()) < *c.NotBefore {
		return fmt.Errorf("令牌尚未生效")
	}
	if c.Expiry != nil && float64(now.Unix()) >= *c.Expiry {
		return fmt.Errorf("令牌已过期")
	}
	return nil
}

// identityClaims 是旧式证书链最后一段里的内容。
type identityClaims struct {
	timeClaims
	ExtraData struct {
		XUID        string `json:"XUID"`
		Identity    string `json:"identity"`
		DisplayName string `json:"displayName"`
		TitleID     string `json:"titleId"`
	} `json:"extraData"`
	IdentityPublicKey string `json:"identityPublicKey"`
}

// tokenClaims 是新式多人令牌里的内容。
type tokenClaims struct {
	timeClaims
	Provider        string `json:"ipt"`
	PlayFabID       string `json:"mid"`
	PlayFabTitleID  string `json:"tid"`
	ClientPublicKey string `json:"cpk"`
	XUID            string `json:"xid"`
	DisplayName     string `json:"xname"`
	Identity        string `json:"leguuid"`
}

// Parse 解析并验证登录请求（Login 包的 ConnectionRequest 字段），now 用于检查令牌的生效与过期时间。
func Parse(request []byte, now time.Time) (*Result, error) {
	env, raw, err := parseEnvelope(request)
	if err != nil {
		return nil, err
	}
	if env.AuthenticationType != nil && *env.AuthenticationType == 1 {
		return nil, ErrGuest
	}

	res := &Result{}
	if env.Token != "" {
		if err := parseTokenLogin(env, now, res); err != nil {
			return nil, err
		}
	} else if err := parseChain(env.Chain, now, res); err != nil {
		return nil, err
	}

	// 末尾的原始令牌是客户端数据，由客户端的身份公钥签名。
	tok, err := parseToken(raw)
	if err != nil {
		return nil, fmt.Errorf("客户端数据令牌: %w", err)
	}
	if err := tok.claimsVerified(res.PublicKey, &res.Client); err != nil {
		return nil, fmt.Errorf("客户端数据令牌: %w", err)
	}
	if err := validate(res.Identity, res.Client); err != nil {
		return nil, err
	}
	return res, nil
}

// parseEnvelope 拆出登录请求的外壳和末尾的原始令牌：两个「小端 int32 长度 + 内容」首尾相接。
func parseEnvelope(request []byte) (*envelope, string, error) {
	if len(request) < 8 {
		return nil, "", errors.New("登录请求太短")
	}
	n := int(binary.LittleEndian.Uint32(request))
	if n <= 0 || n > len(request)-4 {
		return nil, "", fmt.Errorf("证书段长度 %d 不合法（总长 %d）", n, len(request))
	}
	env := &envelope{}
	if err := json.Unmarshal(request[4:4+n], env); err != nil {
		return nil, "", fmt.Errorf("证书段不是 JSON: %w", err)
	}
	if env.Certificate != "" {
		if err := json.Unmarshal([]byte(env.Certificate), &struct {
			Chain *[]string `json:"chain"`
		}{&env.Chain}); err != nil {
			return nil, "", fmt.Errorf("Certificate 字段不是 JSON: %w", err)
		}
	}
	rest := request[4+n:]
	m := int(binary.LittleEndian.Uint32(rest))
	if m < 0 || m > len(rest)-4 {
		return nil, "", fmt.Errorf("客户端数据段长度 %d 不合法（剩余 %d）", m, len(rest))
	}
	if len(rest)-4 != m {
		return nil, "", fmt.Errorf("登录请求末尾多出 %d 字节", len(rest)-4-m)
	}
	return env, string(rest[4 : 4+m]), nil
}

// parseChain 处理旧式证书链：一段表示离线自签，三段表示经过 Xbox Live。
func parseChain(chain []string, now time.Time, res *Result) error {
	if len(chain) != 1 && len(chain) != 3 {
		return fmt.Errorf("证书链长度应为 1 或 3，得到 %d", len(chain))
	}
	head, err := parseToken(chain[0])
	if err != nil {
		return fmt.Errorf("证书链第 1 段: %w", err)
	}
	key, err := parsePublicKey(head.x5u)
	if err != nil {
		return fmt.Errorf("证书链第 1 段的签发公钥: %w", err)
	}
	var claims identityClaims
	if err := head.claimsVerified(key, &claims); err != nil {
		return fmt.Errorf("证书链第 1 段: %w", err)
	}
	if err := claims.validAt(now); err != nil {
		return fmt.Errorf("证书链第 1 段: %w", err)
	}
	res.Identity.Authenticated = len(chain) == 3 && key.Equal(mojangKey)

	// 从第二段起，每一段都由前一段 identityPublicKey 指出的密钥签发。
	for i := 1; i < len(chain); i++ {
		key, err = parsePublicKey(claims.IdentityPublicKey)
		if err != nil {
			return fmt.Errorf("证书链第 %d 段的签发公钥: %w", i, err)
		}
		tok, err := parseToken(chain[i])
		if err != nil {
			return fmt.Errorf("证书链第 %d 段: %w", i+1, err)
		}
		if err := tok.claimsVerified(key, &claims); err != nil {
			return fmt.Errorf("证书链第 %d 段: %w", i+1, err)
		}
		if err := claims.validAt(now); err != nil {
			return fmt.Errorf("证书链第 %d 段: %w", i+1, err)
		}
		if claims.Issuer != "Mojang" {
			return fmt.Errorf("证书链第 %d 段的签发方是 %q，应为 Mojang", i+1, claims.Issuer)
		}
	}
	if res.Identity.Authenticated != (claims.ExtraData.XUID != "") {
		return errors.New("只有登录了 Xbox Live 的证书链才应带 XUID")
	}
	res.Identity.XUID = claims.ExtraData.XUID
	res.Identity.UUID = claims.ExtraData.Identity
	res.Identity.DisplayName = claims.ExtraData.DisplayName
	res.Identity.TitleID = claims.ExtraData.TitleID

	res.PublicKey, err = parsePublicKey(claims.IdentityPublicKey)
	if err != nil {
		return fmt.Errorf("身份公钥: %w", err)
	}
	return nil
}

// parseTokenLogin 处理新式多人令牌。令牌的签发方需要在线校验，这里不验证，只提取身份。
func parseTokenLogin(env *envelope, now time.Time, res *Result) error {
	tok, err := parseToken(env.Token)
	if err != nil {
		return fmt.Errorf("多人令牌: %w", err)
	}
	var claims tokenClaims
	if err := json.Unmarshal(tok.claims, &claims); err != nil {
		return fmt.Errorf("多人令牌的负载不是预期的 JSON: %w", err)
	}
	if err := claims.validAt(now); err != nil {
		return fmt.Errorf("多人令牌: %w", err)
	}
	res.PublicKey, err = parsePublicKey(claims.ClientPublicKey)
	if err != nil {
		return fmt.Errorf("多人令牌里的客户端公钥: %w", err)
	}
	res.Identity = Identity{
		XUID:        claims.XUID,
		UUID:        claims.Identity,
		DisplayName: claims.DisplayName,
		Unverified:  true,
	}
	if res.Identity.UUID == "" && claims.XUID != "" {
		res.Identity.UUID = uuidFromXUID(claims.XUID)
	}
	// 证书链若同时存在且有效，用其中的 titleId 补全身份。
	if claims.XUID != "" && len(env.Chain) == 3 {
		var legacy Result
		if err := parseChain(env.Chain, now, &legacy); err == nil && legacy.Identity.Authenticated && legacy.Identity.TitleID != "" && legacy.Identity.XUID == claims.XUID {
			res.Identity.TitleID = legacy.Identity.TitleID
		}
	}
	return nil
}

// uuidFromXUID 用 XUID 推出 UUID：名字空间 "pocket-auth-1-xuid:" 加 XUID 的 MD5，整理成版本 3。
func uuidFromXUID(xuid string) string {
	sum := md5.Sum([]byte("pocket-auth-1-xuid:" + xuid))
	sum[6] = (sum[6] & 0x0f) | 0x30
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// isUUID 判断 s 是否是 32 个十六进制字符，或 8-4-4-4-12 的带连字符形式。
func isUUID(s string) bool {
	if hexUUID(s) {
		return true
	}
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	return hexUUID(s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:])
}

func hexUUID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isHexDigit(s[i]) {
			return false
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// validate 检查身份与客户端数据里足以伤害服务端的字段。
func validate(id Identity, c ClientData) error {
	if id.XUID != "" {
		if _, err := strconv.ParseUint(id.XUID, 10, 64); err != nil {
			return fmt.Errorf("XUID 不是数字: %q", id.XUID)
		}
	}
	if id.UUID != "" && !isUUID(id.UUID) {
		return fmt.Errorf("身份 UUID 不是合法的 UUID: %q", id.UUID)
	}
	if id.DisplayName == "" || len(id.DisplayName) > 64 {
		return fmt.Errorf("玩家名长度不合法: %d", len(id.DisplayName))
	}
	for _, r := range id.DisplayName {
		if unicode.IsControl(r) {
			return errors.New("玩家名含有控制字符")
		}
	}
	if len(c.ServerAddress) > 512 {
		return fmt.Errorf("服务器地址过长: %d", len(c.ServerAddress))
	}
	return nil
}
