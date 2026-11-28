# GOUGOMC_CORE · 项目记忆 / 新 Agent 交接

> 本文件是给接手 Agent 的项目记忆。先读这里，再读 `README.md` 与 `docs/architecture.md`。
> 所有协议事实均经仓库外 oracle（gophertunnel 编码器）与 dragonfly 对照服抓包、真实客户端三重核实。

## 0. 定位与硬约束
- Go 标准库**零第三方依赖**自研基岩版服务端，目标 **1.26.60 / 协议 2225**。许可证 **AGPL-3.0**（用户已接受）。
- 参考库（**dragonfly / BDS / Nukkit-MOT(nkmot) / PocketMine-MP(pmmp) / Geyser / WaterdogPE**）**只作仓库外事实核对与验证对端，绝不进项目依赖**。dragonfly=Go协议/世界/mcdb；BDS=官方行为/存档基准；Nukkit-MOT=多版本/红石/AI/插件；PMMP=协议/实体/容器/表单；Geyser=Java↔基岩翻译；WaterdogPE=跨服代理。
- 用户称呼「苟大豆老板」，回复简体中文。提交信息中文「模块： 做了什么」。
- 仓库：`/Users/gouxiaodou/Desktop/GOUGOMC_CORE`，module 名 `gougomc/core`（tmpdump 等临时程序 import 用 `gougomc/core/internal/...`）。

## 1. 当前状态（0.13.0）
- 提交链：`123c990`(进世界0.8)→`f0694ce`(流式0.9)→`3f573a1`(游戏模式0.10)→`e9b340f`(世界状态0.11)→`bf7066b`(移除PlayerList)→`96dd3e3`(超平坦0.12)→`d36308e`(完整注册表0.13)→`630c74b`(文档)→`a1649e4`(LevelDB阶段1)→`b70319e`(SSTable阶段2)→`86c7329`(DB引擎阶段3-5)。
- 真机已验证：NetherNet 进世界、行走、流式区块、创造飞行、`/gamemode` 四模式、超平坦、创造背包全物品。
- **自研 LevelDB 已对真实 BDS 存档验证可读**（78209 键），见 §8。
- 运行二进制 `bin/gougomc-core`，日志 `/tmp/gougomc-core.log`（重启前先 `cp` 另存 realphoneN.log）。

## 2. 环境与命令（macOS，BSD）
- 动仓库前确认环境在 Mac（`client:582478:3013109422766679`）；用户发消息时常切到 vm，需 `manage_environment switch`。
- 构建 `go build -o bin/gougomc-core ./cmd/gougomc-core`。
- 启动 `(nohup ./bin/gougomc-core -debug > /tmp/gougomc-core.log 2>&1 &)`。
- 停 `pid=$(lsof -nP -iTCP:19132 -sTCP:LISTEN -t) && kill -9 $pid`。
- 验证 `gofmt -l . ; go vet ./... && go test -count=1 -race ./...`。
- 提交 `git -c user.name=gougocoffee -c user.email=gougocoffee@users.noreply.github.com commit`。
- BSD：`sed -i ''`、无 timeout/pkill。重建/杀/启前台串行。

## 3. 包 ID（协议 2225，id.go iota 核实，IDCameraInstruction 跳号）
Login1 PlayStatus2 STCHandshake3 CTCHandshake4 Disconnect5 ResourcePacksInfo6 ResourcePackStack7 ResourcePackClientResponse8 Text9 SetTime10 StartGame11 UpdateBlock21 LevelEvent25 UpdateAttributes29 MobEquipment31 SetActorData39 SetHealth42 SetSpawnPosition43 ContainerOpen46 ContainerClose47 InventoryContent49 InventorySlot50 CraftingData52 LevelChunk58 SetDifficulty60 SetPlayerGameType62 PlayerList63 RequestChunkRadius69 ChunkRadiusUpdated70 GameRulesChanged72 AvailableCommands76 NetworkChunkPublisherUpdate121 BiomeDefinitionList122 LevelSoundEvent123 PlayerAuthInput144 CreativeContent145 ItemStackResponse148 UpdatePlayerGameType151 PacketViolationWarning156 ItemRegistry162 DimensionData172 SubChunk174 UpdateAbilities187 RequestAbility184 FeatureRegistry191 RequestNetworkSettings193 UnlockedRecipes199 TrimData302 ServerBoundLoadingScreen312 JigsawStructureData313 CurrentStructureFeature314 MovementEffect318 VoxelShapes337 NetworkSettings143。
PlayStatus：0登录成功 1客户端旧 2服务端旧 3PlayerSpawn（**3 必须在区块前发**，否则与 SetLocalPlayerAsInitialised 互等死锁）。

## 4. 关键编码语义（踩过的坑）
- NBT 前缀：`io.Bytes`(ActorIdentifiers)/`io.NBT`(Jigsaw/PropertyData)=裸字节无长度前缀；`io.ByteSlice`(LevelChunk RawPayload/Skin 各图)=varuint32 长度前缀。
- 区块：SubChunkVersion9；头[9][层数][绝对Y索引=数组索引-4]；network 调色板头 bits<<1|1；均匀单entry头0x01+zigzag值(无计数)；索引序 x|z<<4|y<<8。**群系 network 调色板也用 zigzag varint32**。主世界 24 子chunk [-64,320)，客户端按整维度高度读群系，少发越界崩。
- 超平坦（dragonfly 预设[草,泥土,泥土,基岩]）：地形在数组索引0=绝对Y-64基岩/-63,-62泥土/-61草；出生 y-60。vanilla runtimeID：air18894 stone3317 dirt14825 grass16313 bedrock19770；plains biome1。
- NetworkChunkPublisherUpdate 半径单位=**方块**=chunkRadius<<4。
- 能力：RequestAbility 用索引枚举(Flying=9)；UpdateAbilities 用位掩码。创造 base=0xD3F，飞行+0x200=0xF3F；生存0x3F 冒险0x3C 旁观base0x3F+额外旁观层。AbilityLayer=uint16Type+uint32Abilities+uint32Values+3×float32。
- 飞行双路径：RequestAbility(184) + PlayerAuthInput 偏移32 稀疏标志列表(varuint32计数+zigzag索引) StartFlying42/StopFlying43。
- UpdatePlayerGameType151=varint32+varint64(zigzag)+varuint64。SetPlayerGameType62=varint32。
- Text：系统消息结尾有 FilteredMessage 可选bool(0)；客户端聊天=TextTypeChat(1)，/命令走聊天。
- **PlayerList63 坑**：action=varuint32 variant(1=add)+uint8 legacy(0) 两字节；Skin 结构 gophertunnel v1.63 与 1.26.60 不符（invalid enum value），**暂移除**，见看板#15。
- StartGame 尾四 string=ServerID/ScenarioID/WorldID/OwnerID；**WorldID 必须非空且随版本变化**，否则客户端缓存旧世界不刷新地形。
- 完整 vanilla 注册表固化在 `internal/protocol/data/*.bin`（go:embed）：item_registry/creative_content/crafting_data/trim_data，源自 dragonfly 抓包。

## 5. 验证方法（核心工具，仓库外）
- oracle `/tmp/worldcheck`（gophertunnel v1.63.0，GOPROXY=off）：`try(file, &packet.X{})` 逐包解码报 consumed N/M。main.go 用 `try("/tmp/xx.bin",&packet.X{})` 签名。
- 生成 .bin：仓库内临时 `tmpdump`（import `gougomc/core/internal/protocol`，go run 后 rm -rf）。
- dragonfly 对照 `/tmp/dfcheck`（已停）；抓包 `/tmp/df-packets.bin` + 逐包 `/tmp/df-NNN-ID.bin`，用 `dumpread.py` 读。
- 真机：Mac BlueStacks（adb `/Applications/BlueStacks.app/Contents/MacOS/hd-adb connect 127.0.0.1:5555`，无root）1.26.60；手机192.168.31.81 1.26.62。APK `/Users/gouxiaodou/Downloads/Minecraft PE 1.26.62.1 v8a.apk`；BDS `/Users/gouxiaodou/Downloads/bedrock-server-1`。
- 客户端违规包=156，Marshal=varint32 Type+Severity+PacketID+String，可解出 offending PacketID 定位坏包。

## 6. 已验证死路（别再试）
pkill、tcpdump、后台化重建链、Go锁重入、等客户端回退UDP RakNet、BlueStacks NAT UDP（RakNet19133不可达/NetherNet TCP可达）、adb root、读crash dmp。

## 7. 看板与待办
已完成#1-#14、#16、#17、#18(自研LevelDB引擎)。待办：#15 PlayerList皮肤兼容；#19 方块挖/放服务器权威；#20 背包/容器权威；#21 世界加载/持久化接入自研LevelDB；令牌签发方校验；实体/AI/红石/维度（见 README 分组路线图）；CORDPE 跨服代理（独立项目）。

## 8. 自研 LevelDB（internal/world/leveldb，标准库）
- 目标：读/写 BDS/vanilla 世界存档，替代 dragonfly 的第三方 goleveldb。
- 已实现：varint32/64、CRC32c 掩码、raw-snappy 解压、32KB WAL 记录读取(full/first/middle/last)、SSTable 读/写(前缀压缩+restart+index+footer magic 0xdb4775248b80fb57)、VersionEdit/MANIFEST(含tag5/tag9)/CURRENT、DB Open/Put/Get/Close/Iterate、memtable 刷写。
- **块压缩类型**：0=none 1=snappy 2=zlib 4=Mojang raw-deflate（compress/flate）。真实 BDS 用 4。
- internalKey=user_key+8B LE(seq<<8|type)，type1=value 0=del。
- 真实样本：`/Users/gouxiaodou/Downloads/_2026-11-27@21-06-49`（db/ 000017/18.ldb+MANIFEST-000020）；副本 `/tmp/bds-real`。读出78209键、~local_player 731B。BlueStacks 无root读不了客户端存档（Structure needs cleaning）。
- 子区块键：x int32LE+z int32LE+dim byte+'/'(0x2f)+idx；版本','(0x2c)；finalisation'+'(0x2b)；'~local_player'。
- 下一步(#21)：读 level.dat NBT、解码子区块(版本1/8/9)为调色板供 LevelChunk、挖放写回持久化。