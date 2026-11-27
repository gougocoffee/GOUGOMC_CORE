package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
)

// pipeTransport 是内存里的双向通道，模拟 RakNet 连接。
type pipeTransport struct {
	toServer, toClient chan []byte
	once               sync.Once
}

func newPipe() (*pipeTransport, *pipeTransport) {
	p := &pipeTransport{toServer: make(chan []byte, 64), toClient: make(chan []byte, 64)}
	return p, p
}

func (p *pipeTransport) ReadPacket() ([]byte, error) { return <-p.toServer, nil }
func (p *pipeTransport) WritePacket(b []byte) error  { p.toClient <- b; return nil }
func (p *pipeTransport) RemoteAddr() net.Addr        { return pipeAddr{} }
func (p *pipeTransport) Close() error {
	p.once.Do(func() { close(p.toServer) })
	return nil
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// testClient 扮演客户端。成帧用同一个 batch 包，而登录令牌、签名与密钥协商
// 全部在这里用标准库独立实现，不经过 login 包。
type testClient struct {
	t     *testing.T
	pipe  *pipeTransport
	codec *batch.Codec
}

func newTestClient(t *testing.T, p *pipeTransport) *testClient {
	return &testClient{t: t, pipe: p, codec: batch.New()}
}

func (c *testClient) send(id uint32, body []byte) {
	c.t.Helper()
	p := wire.PutHeader(nil, id, 0, 0)
	data, err := c.codec.Encode([][]byte{append(p, body...)})
	if err != nil {
		c.t.Fatal(err)
	}
	c.pipe.toServer <- data
}

// expect 读取下一个批次，要求里面恰好有一个数据包且 ID 一致。
func (c *testClient) expect(id uint32) []byte {
	c.t.Helper()
	data := <-c.pipe.toClient
	packets, err := c.codec.Decode(data)
	if err != nil || len(packets) != 1 {
		c.t.Fatalf("解码 = %x, %v", packets, err)
	}
	got, _, _, body, err := wire.Header(packets[0])
	if err != nil || got != id {
		c.t.Fatalf("收到 id=%d（期望 %d）, %v", got, id, err)
	}
	return body
}

func TestLoginFlow(t *testing.T) {
	server, client := newPipe()
	done := make(chan *Session, 1)
	go func() {
		s, err := Login(server, nil)
		if err != nil {
			t.Error(err)
		}
		done <- s
	}()

	c := newTestClient(t, client)
	c.send(packetRequestNetworkSettings, beInt32(int32(protocol.CurrentProtocol)))

	// 网络设置本身不压缩：0xfe 之后直接是包头。
	raw := <-client.toClient
	if raw[0] != 0xfe || raw[1] == 0 || raw[1] == 0xff {
		t.Fatalf("网络设置不应带压缩标记: % x", raw[:4])
	}
	// 客户端在收到之前还没有启用压缩，所以用未压缩的编解码器解析。
	packets, err := c.codec.Decode(raw)
	if err != nil || len(packets) != 1 {
		t.Fatalf("解码 = %x, %v", packets, err)
	}
	id, _, _, body, _ := wire.Header(packets[0])
	// uint16 阈值、uint16 算法、bool、uint8、float32，共 10 字节。
	if id != packetNetworkSettings || len(body) != 10 ||
		binary.LittleEndian.Uint16(body) != batch.DefaultThreshold || binary.LittleEndian.Uint16(body[2:]) != batch.Flate {
		t.Fatalf("网络设置 id=%d 负载=%x", id, body)
	}
	if err := c.codec.EnableCompression(batch.Flate, batch.DefaultThreshold); err != nil {
		t.Fatal(err)
	}

	// 登录请求：离线的自签证书链。
	clientKey, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	pub := pubB64(&clientKey.PublicKey)
	chain := signJWT(t, clientKey, map[string]any{"alg": "ES384", "x5u": pub}, map[string]any{
		"exp":               time.Now().Unix() + 3600,
		"extraData":         map[string]any{"displayName": "苟豆", "identity": "0d2a2659-e3bd-3862-b7d5-5a0a97efaa17"},
		"identityPublicKey": pub,
	})
	rawToken := signJWT(t, clientKey, map[string]any{"alg": "ES384", "x5u": pub},
		map[string]any{"ServerAddress": "127.0.0.1:19132", "DeviceOS": 7, "GameVersion": "1.26.60"})
	cert, _ := json.Marshal(map[string]any{"chain": []string{chain}})
	request := binary.LittleEndian.AppendUint32(nil, uint32(len(cert)))
	request = append(request, cert...)
	request = binary.LittleEndian.AppendUint32(request, uint32(len(rawToken)))
	request = append(request, rawToken...)
	loginBody := wire.PutBytes(beInt32(int32(protocol.CurrentProtocol)), request)
	c.send(packetLogin, loginBody)

	// 加密握手：已压缩、未加密。
	handshake, _, err := wire.String(c.expect(packetServerToClientHandshake))
	if err != nil {
		t.Fatal(err)
	}
	serverPub, claims := parseJWT(t, handshake)
	salt, err := base64.RawStdEncoding.DecodeString(jsonField(t, claims, "salt"))
	if err != nil || len(salt) != 16 {
		t.Fatalf("盐 = %x, %v", salt, err)
	}
	// 客户端一侧独立算会话密钥：SHA-256(盐 || ECDH 共享密钥)。
	local, _ := clientKey.ECDH()
	remote, _ := serverPub.ECDH()
	secret, err := local.ECDH(remote)
	if err != nil {
		t.Fatal(err)
	}
	c.codec.EnableEncryption(sha256.Sum256(append(salt, secret...)))
	c.send(packetClientToServerHandshake, nil)

	status, rest, err := beInt32From(c.expect(packetPlayStatus))
	if err != nil || len(rest) != 0 || status != statusLoginSuccess {
		t.Fatalf("PlayStatus = %d, %x, %v", status, rest, err)
	}

	s := <-done
	if s == nil {
		t.Fatal("服务端登录失败")
	}
	if s.Identity.DisplayName != "苟豆" || s.Identity.UUID != "0d2a2659-e3bd-3862-b7d5-5a0a97efaa17" {
		t.Fatalf("身份 = %+v", s.Identity)
	}
	if s.Client.ServerAddress != "127.0.0.1:19132" || s.Client.DeviceOS != 7 {
		t.Fatalf("客户端数据 = %+v", s.Client)
	}
	if !s.Identity.Authenticated {
		t.Log("离线自签链：未认证 Xbox Live（符合预期）")
	}
}

func TestLoginProtocolMismatch(t *testing.T) {
	for _, tc := range []struct {
		client int32
		status int32
	}{
		{int32(protocol.CurrentProtocol) - 1, statusLoginFailedClient},
		{int32(protocol.CurrentProtocol) + 1, statusLoginFailedServer},
	} {
		server, client := newPipe()
		c := newTestClient(t, client)
		c.send(packetRequestNetworkSettings, beInt32(tc.client))
		if _, err := Login(server, nil); err == nil {
			t.Fatalf("协议 %d 应当登录失败", tc.client)
		}
		body, _, _ := beInt32From(c.expect(packetPlayStatus))
		if body != tc.status {
			t.Fatalf("协议 %d 时 PlayStatus = %d，期望 %d", tc.client, body, tc.status)
		}
	}
}

func TestLoginRejectsUnexpectedPacket(t *testing.T) {
	server, client := newPipe()
	c := newTestClient(t, client)
	c.send(packetLogin, nil)
	if _, err := Login(server, nil); !errors.Is(err, ErrUnexpectedPacket) {
		t.Fatalf("期望 ErrUnexpectedPacket，得到 %v", err)
	}
}

func TestLoginClientDisconnect(t *testing.T) {
	server, client := newPipe()
	c := newTestClient(t, client)
	// 原因 1 是带符号变长整数 2；不隐藏断开画面；消息 "bye"；过滤后的消息为空。
	body := append([]byte{2, 0}, wire.PutString(nil, "bye")...)
	body = wire.PutString(body, "")
	c.send(packetDisconnect, body)
	_, err := Login(server, nil)
	if err == nil || !strings.Contains(err.Error(), "bye") {
		t.Fatalf("应当报告客户端主动断开及消息，得到 %v", err)
	}
}

func TestLoginBadRequest(t *testing.T) {
	server, client := newPipe()
	done := make(chan error, 1)
	go func() {
		_, err := Login(server, nil)
		done <- err
	}()
	c := newTestClient(t, client)
	c.send(packetRequestNetworkSettings, beInt32(int32(protocol.CurrentProtocol)))
	<-client.toClient
	c.codec.EnableCompression(batch.Flate, batch.DefaultThreshold)
	// 登录请求被篡改：证书段长度指向了不存在的数据。
	c.send(packetLogin, wire.PutBytes(beInt32(int32(protocol.CurrentProtocol)), []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0}))
	if err := <-done; err == nil {
		t.Fatal("畸形的登录请求应当被拒绝")
	}
	if status, rest, err := beInt32From(c.expect(packetPlayStatus)); err != nil || len(rest) != 0 || status != statusLoginFailedClient {
		t.Fatalf("PlayStatus = %d, %x, %v", status, rest, err)
	}
}

// ---------- 独立实现的客户端侧辅助 ----------

func pubB64(pub *ecdsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	return base64.StdEncoding.EncodeToString(der)
}

func signJWT(t *testing.T, key *ecdsa.PrivateKey, header, claims any) string {
	t.Helper()
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	digest := sha512.Sum384([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 96)
	r.FillBytes(sig[:48])
	s.FillBytes(sig[48:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// parseJWT 取出头部的 x5u 公钥和原始负载，并验证签名。
func parseJWT(t *testing.T, s string) (*ecdsa.PublicKey, []byte) {
	t.Helper()
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		t.Fatalf("令牌段数 = %d", len(parts))
	}
	h, _ := base64.RawURLEncoding.DecodeString(parts[0])
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	var header struct {
		Alg string `json:"alg"`
		X5U string `json:"x5u"`
	}
	if err := json.Unmarshal(h, &header); err != nil || header.Alg != "ES384" {
		t.Fatalf("令牌头 = %s, %v", h, err)
	}
	der, _ := base64.StdEncoding.DecodeString(header.X5U)
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.(*ecdsa.PublicKey)
	digest := sha512.Sum384([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])) {
		t.Fatal("握手令牌签名无效")
	}
	return pub, claims
}

func jsonField(t *testing.T, claims []byte, name string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(claims, &m); err != nil {
		t.Fatal(err)
	}
	v, _ := m[name].(string)
	return v
}
