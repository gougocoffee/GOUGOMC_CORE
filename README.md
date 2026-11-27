# GOUGOMC_CORE

GOUGOMC_CORE 是一个用 Go 编写的 Minecraft 基岩版服务端核心，目标游戏版本 **1.26.60**。

不依赖任何第三方库：RakNet 传输、协议编解码、NBT、世界存储、区块调色板、实体同步等全部为原生实现，仅使用 Go 标准库。

## 现状

早期开发阶段。已实现 RakNet 传输层（UDP 通道）和登录阶段：

- 客户端能发现本服务器、协商 MTU 并完成 RakNet 握手。
- 协商网络设置并启用压缩（flate）。
- 解析登录请求（离线自签证书链、Xbox Live 三段证书链、1.26.10 起的新式多人令牌），从中取出玩家身份与客户端信息。
- 完成加密握手（ECDH P-384 + AES-256-CTR，带逐批次校验），向客户端报告登录成功。

已实现 NetherNet 到 DTLS 为止，全部只用标准库：HTTP 信令、SDP 提议解析与应答、客户端与服务端的身份断言（ES384 指纹签名）、STUN 绑定应答（ICE-lite）、DTLS 1.2 被动方握手（ECDHE_ECDSA + AES-128-GCM，扩展主密钥，客户端证书指纹绑定）。STUN 以 RFC 5769 官方样本为准，DTLS 的 PRF 与记录层有独立算出的已知答案测试，并曾用仓库外的独立 DTLS 对端完成整条握手与加密应用数据收发。SCTP 被动方（CRC32c、四次握手、SACK/DATA 可靠传输）与 DCEP 数据通道已实现，并用仓库外的独立 SCTP/DCEP 对端验证过两条通道的打开与消息收发；数据通道上的游戏包接入入服流程尚未实现，进不了世界。

STUN 的解析与应答以规范 RFC 5769 的官方样本为准（见 `stun_test.go`），并另用独立实现做过对端检验。


新式令牌的在线身份校验、进入世界所需的后续数据包也尚未实现。NetherNet 身份断言里的令牌同样不验签发方，只验它确实签署了这份提议。

**尚未用真实游戏客户端验证过登录阶段**，目前只有自带测试与 OpenSSL 的独立基准。

## 功能计划

- [x] RakNet 传输层：UDP 路由、MTU 协商、可靠性、分片重组、重传
- [ ] RakNet 传输层：NetherNet（TCP）通道（HTTP 信令、SDP、身份断言、STUN/ICE、DTLS 1.2 握手、SCTP、DCEP 数据通道已完成；游戏包接入未完成）
- [x] 传输加密（ECDH P-384 + AES）与登录链解析
- [x] 游戏包成帧：压缩（flate）与加密校验
- [ ] 新式多人令牌的在线身份校验
- [ ] StartGame / CreativeContent / 完整入服流程
- [ ] 区块发送、调色板编码、区块视野管理
- [ ] BDS 世界（LevelDB）读取与世界存储
- [ ] 实体系统与数据驱动 NPC
- [ ] 自定义方块 / 自定义物品
- [ ] 容器、表单、命令
- [ ] 资源包下发（含内容密钥加密包）
- [ ] 跨服代理 GOUGOMC_CORDPE（独立项目，另行发布）

## 构建

要求 Go 1.26 及以上。

```bash
go build -o bin/gougomc-core ./cmd/gougomc-core
```

## 运行

```bash
./bin/gougomc-core
```

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-addr` | `:19132` | RakNet 监听地址 |
| `-name` | `GOUGOMC` | 服务器列表里显示的名称 |
| `-sub` | `GOUGOMC_CORE` | 服务器列表里显示的副标题 |
| `-max` | `20` | 服务器列表里显示的最大人数 |
| `-gamemode` | `Survival` | 服务器列表里显示的游戏模式 |

## 测试

```bash
go test -race ./...
```

## 目录结构

```
cmd/gougomc-core/            程序入口
internal/nethernet/         NetherNet 通道：HTTP 信令、SDP、身份断言、STUN
internal/protocol/           目标游戏版本、协议号与服务器列表公告串
internal/transport/raknet/   RakNet 传输层：报文格式、帧与确认、连接、监听
internal/wire/                变长整数、字符串、字节串与包头
internal/batch/               游戏包成帧：0xfe 批次、压缩、加密与校验
internal/login/               登录请求解析、JWT（ES384）、加密握手材料
internal/server/              入服流程（当前到登录成功为止）
internal/                    其余内部包（world / entity / player 等，按计划逐步建立）
docs/                        文档
data/                        运行时数据表（不入库，见 .gitignore）
```

## 开发约定

- 仅使用 Go 标准库，不引入第三方依赖。
- 提交信息用中文，格式为「模块: 做了什么」。
- 每个协议实现需附带对应版本的包格式测试。

## 协议

GNU Affero General Public License v3.0（AGPL-3.0），全文见 [LICENSE](LICENSE)。
