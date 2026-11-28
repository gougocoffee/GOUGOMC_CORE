# GOUGOMC_CORE

GOUGOMC_CORE 是一个用 Go 编写的 Minecraft 基岩版服务端核心，目标游戏版本 **1.26.60**。

不依赖任何第三方库：RakNet 传输、协议编解码、NBT、世界存储、区块调色板、实体同步等全部为原生实现，仅使用 Go 标准库。

## 现状

版本 **0.14.0**。已用**真实游戏客户端**（BlueStacks 安卓 1.26.60、手机 1.26.62）经 **NetherNet** 全链路验证：进世界、行走、区块随移动流式补发、创造飞行与 `/gamemode` 切换，均真机实证。

- **NetherNet 全链路（仅标准库）**：HTTP 信令、SDP 提议/应答、身份断言（ES384 指纹签名）、STUN/ICE-lite、DTLS 1.2 被动握手（ECDHE_ECDSA + AES-128-GCM、EMS、证书指纹绑定）、SCTP（CRC32c、四次握手、SACK/DATA）、DCEP 双数据通道，游戏包已接入入服流程。
- **进入世界**：StartGame、注册表（**完整 vanilla 物品/创造栏/配方/纹饰**，固化抓包数据）、群系表、JigsawStructureData、VoxelShapes、超平坦区块（dragonfly 预设：底部基岩+双泥土+草）、出生属性/物品栏/能力/游戏模式/名字牌/世界时间/游戏规则。
- **游戏模式**：四模式能力值算法（对照 dragonfly）、`UpdatePlayerGameType(151)` 本地模式、飞行双路径（`RequestAbility(184)` + `PlayerAuthInput` 42/43 标志）、`/gamemode`（`/gm`）聊天命令。
- **流式区块**：解析 `PlayerAuthInput(144)` 位置，按视距圆由近及远限流补发，跨区块更新 `NetworkChunkPublisherUpdate`。
- **自研 LevelDB（标准库）**：snappy/zlib/raw-deflate 解压、SSTable、MANIFEST/CURRENT、WAL、DB 读写引擎；已对**真实 BDS/vanilla 存档**验证可读（7.8 万键，含子区块与 `~local_player`）。
- **世界加载/持久化（#21）**：`internal/world` 提供器读 `level.dat`（出生点/世界名）与子区块（版本 1/8/9，磁盘方块状态 NBT 调色板）+ 群系，缺失区块生成超平坦；方块写回版本 9 存档（区块版本 42、`'6'` 完成键、`'+'` 3D 群系）。已对真实 BDS 世界「忆江南」全管线验证（磁盘→网络负载经 dragonfly 解码逐格吻合，47 采样点 0 失败）。
- **方块状态注册表**：`internal/block` 固化完整 vanilla 方块状态表（23960 项，网络 varint NBT），runtimeID ↔ (name, states) 双向映射 + 默认属性补齐；`internal/nbt` 标准库 NBT 编解码（大端/小端/网络变长三模式）。
- **方块挖/放服务器权威（#19）**：解析 `InventoryTransaction(20)` UseItem（挖掘/放置），按世界状态校验后落块、回 `UpdateBlock(21)` 确认或纠正客户端预测，脏区块定时/关服刷写。解析器经 gophertunnel 编码向量交叉验证，服务端落块经单测验证（真机待验）。

**尚未实现**：方块掉落物、`PlayerList(63)` 皮肤（与 1.26.60 编码不符，暂移除）、新式令牌签发方在线校验、正常地形生成器、实体/容器/表单系统。

验证方法：仓库外 oracle（gophertunnel 编码器）逐包解码校验 + dragonfly 对照服抓包 + 真机行走/飞行实证。

## 功能计划

对标 BDS / dragonfly / Nukkit-MOT / PocketMine-MP 的完整基岩版核心能力，分组推进：

**传输与接入**
- [x] RakNet 传输层：UDP 路由、MTU 协商、可靠性、分片重组、重传
- [x] NetherNet（TCP）全链路：信令/SDP/身份断言/ICE/DTLS/SCTP/DCEP + 游戏包接入
- [x] 传输加密（ECDH P-384 + AES）与登录链解析
- [x] 游戏包成帧：压缩（flate）与加密校验
- [x] 资源包协商（空包流程）
- [ ] 资源包下发（含内容密钥加密包）
- [ ] 新式多人令牌签发方在线校验
- [ ] 多协议版本适配（Nukkit-MOT 式多版本接入）

**世界**
- [x] StartGame / 完整入服 / 进世界（真机验证）
- [x] 超平坦地图（dragonfly 预设）
- [x] 区块发送、调色板编码、流式区块视野管理
- [x] 出生后世界状态：SetTime / GameRules / SetActorData
- [x] **自研 LevelDB（标准库）读/写 BDS 世界存档**（真实存档验证可读）
- [x] 世界加载/持久化接入自研 LevelDB（level.dat / 子区块解码 / 挖放写回，真实存档全管线验证）
- [ ] 世界持久化与多世界管理
- [ ] 正常地形生成器（噪声/洞穴/矿物/结构）
- [ ] 下界 / 末地维度与传送门
- [ ] 光照 / 天气 / 昼夜

**方块与物品**
- [x] 完整 vanilla 注册表：物品 / 创造栏 / 配方 / 纹饰
- [x] 方块挖/放服务器权威确认（InventoryTransaction 校验 + UpdateBlock + 持久化）
- [ ] 方块掉落物与拾取
- [ ] 方块实体（箱子/熔炉/告示牌/漏斗）
- [ ] 红石系统（Nukkit-MOT / PMMP 式）
- [ ] 自定义方块 / 自定义物品
- [ ] 附魔 / 铁砧 / 砂轮 / 药水与效果

**实体**
- [ ] 实体系统与数据驱动 NPC
- [ ] 生物 AI（Nukkit-MOT 式行为树）
- [ ] 弹射物 / 掉落物 / 经验球 / 下落方块
- [ ] 坐骑 / 船 / 矿车

**玩家**
- [x] 游戏模式：四模式能力 / 151 本地模式 / 飞行双路径 / `/gamemode`
- [x] 出生属性 / 物品栏同步
- [ ] 背包 / 容器交互服务器权威（ItemStackRequest/Response）
- [ ] 饥饿 / 生命 / 伤害 / 死亡 / 重生
- [ ] 经验 / 等级 / 进度
- [ ] PlayerList / 皮肤（1.26.60 兼容）
- [ ] 表单 / UI（ModalForm / ServerSettings）
- [ ] 计分板 / 标题 / ActionBar / BossBar
- [ ] 权限 / OP / 完整命令系统

**社交与运维**
- [ ] 聊天 / 命令完善
- [ ] 白名单 / 封禁 / allowlist
- [ ] 插件 / 扩展事件 API
- [ ] 跨服代理 GOUGOMC_CORDPE（独立项目，参考 WaterdogPE）
- [ ] Java↔基岩跨平台互通（参考 Geyser）
- [ ] 性能 / 并发 / 多核优化

## 参考核心（仓库外核对，绝不作依赖）

实现与排错时可对照以下成熟核心的**源码/抓包/行为**，但本项目仅用 Go 标准库，不引入任何第三方依赖：

| 项目 | 语言 | 主要参考价值 |
| --- | --- | --- |
| [dragonfly](https://github.com/df-mc/dragonfly) | Go | 基岩协议编码、世界/区块/能力/游戏模式、mcdb(BDS LevelDB) 键位与生成器 |
| [BDS](https://www.minecraft.net/download/server/bedrock) | C++ | 官方行为基准、世界存档格式、注册表与包事实 |
| [Nukkit-MOT](https://github.com/MemoriesOfTime/Nukkit-MOT) | Java | 多版本接入、红石、生物 AI、插件 API、完整方块/物品 |
| [PocketMine-MP](https://github.com/pmmp/PocketMine-MP) | PHP | 基岩协议、世界格式、实体/容器/表单、插件生态 |
| [Geyser](https://github.com/GeyserMC/Geyser) | Java | Java↔基岩协议翻译、跨平台互通 |
| [WaterdogPE](https://github.com/WaterdogPE/WaterdogPE) | Java | 基岩跨服代理、下游服转发、跨服协议 |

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
internal/protocol/           协议号、包负载编码（世界/注册表/游戏模式）、固化 vanilla 数据
internal/transport/raknet/   RakNet 传输层：报文格式、帧与确认、连接、监听
internal/wire/                变长整数、字符串、字节串与包头
internal/batch/               游戏包成帧：0xfe 批次、压缩、加密与校验
internal/login/               登录请求解析、JWT（ES384）、加密握手材料
internal/server/              入服/进世界/流式区块/游戏模式/聊天命令/方块挖放权威
internal/nbt/                 标准库 NBT 编解码（大端/小端/网络变长三模式）
internal/block/               vanilla 方块状态注册表（23960 项，runtimeID ↔ name+states）
internal/world/               世界提供器：level.dat/子区块/群系解码、超平坦生成、挖放写回
internal/world/leveldb/       自研 LevelDB：snappy/zlib/deflate、SSTable、MANIFEST、WAL、DB 读写
internal/                    其余内部包（entity / player 等，按计划逐步建立）
docs/                        文档
data/                        运行时数据表（不入库，见 .gitignore）
```

## 开发约定

- 仅使用 Go 标准库，不引入第三方依赖。
- 提交信息用中文，格式为「模块: 做了什么」。
- 每个协议实现需附带对应版本的包格式测试。

## 协议

GNU Affero General Public License v3.0（AGPL-3.0），全文见 [LICENSE](LICENSE)。
