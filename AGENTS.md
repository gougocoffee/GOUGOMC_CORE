# GOUGOMC_CORE · 项目记忆 / 新 Agent 交接

> 本文件是给接手 Agent 的项目记忆。先读这里，再读 `README.md` 与 `docs/architecture.md`。
> 所有协议事实均经仓库外 oracle（gophertunnel 编码器）与 dragonfly 对照服抓包、真实客户端三重核实。

## 0. 定位与硬约束
- Go 标准库**零第三方依赖**自研基岩版服务端，目标 **1.26.60 / 协议 2225**。许可证 **AGPL-3.0**（用户已接受）。
- 参考库（**dragonfly / BDS / Nukkit-MOT(nkmot) / PocketMine-MP(pmmp) / Geyser / WaterdogPE**）**只作仓库外事实核对与验证对端，绝不进项目依赖**。dragonfly=Go协议/世界/mcdb；BDS=官方行为/存档基准；Nukkit-MOT=多版本/红石/AI/插件；PMMP=协议/实体/容器/表单；Geyser=Java↔基岩翻译；WaterdogPE=跨服代理。
- 用户称呼「苟大豆老板」，回复简体中文。提交信息中文「模块： 做了什么」。
- 仓库：`/Users/gouxiaodou/Desktop/GOUGOMC_CORE`，module 名 `gougomc/core`（tmpdump 等临时程序 import 用 `gougomc/core/internal/...`）。

## 1. 当前状态（0.14.0）
- 提交链：`123c990`(进世界0.8)→`f0694ce`(流式0.9)→`3f573a1`(游戏模式0.10)→`e9b340f`(世界状态0.11)→`bf7066b`(移除PlayerList)→`96dd3e3`(超平坦0.12)→`d36308e`(完整注册表0.13)→`630c74b`(文档)→`a1649e4`(LevelDB阶段1)→`b70319e`(SSTable阶段2)→`86c7329`(DB引擎阶段3-5)→`bdb9323`/`c49dcde`(文档)→`5312df0`(世界加载/持久化#21+方块挖放#19, 0.14)。
- 真机已验证：NetherNet 进世界、行走、流式区块、创造飞行、`/gamemode` 四模式、超平坦、创造背包全物品。
- **0.14 新增**：`internal/nbt`(三模式NBT)、`internal/block`(23960方块状态注册表)、`internal/world`(提供器：读level.dat/子区块1/8/9/群系、超平坦生成、挖放写回版本9)、`-world`旗标、InventoryTransaction挖放权威+UpdateBlock。真实BDS世界「忆江南」全管线 oracle 验证47点0失败；挖放解析器经 gophertunnel 向量交叉验证、服务端落块单测验证（**真机待验**）。
- 提交链：…`3dfd6f5`(生存摔落/血量/重生)→`327d4b7`(挖块掉落物)。
- **掉落物**：`protocol/drops.go` ItemNetworkID 按名查注册表（dirt3/cobblestone4/stone1）；AddItemActor(15)；石头→圆石/草→泥土/基岩不掉。#19 完成。
- **生存**：`internal/server/survival.go` 摔落>3格扣血、血量属性、死亡自动重生；创造/旁观/飞行免疫。
- **多人**：`internal/server/hub.go` 跨会话广播 方块编辑+聊天；Session.ioMu 保并发安全。玩家可见性(AddPlayer/皮肤)/实体掉落仍缺（#26/#15）。
- **命令**：/gamemode /tp /spawn /time set /save /seed /ver /about /help。
- **假客户端自测**：`internal/testclient`（内存管道+离线自签ES384），`internal/server/fakeclient_test.go` 回归 登录/进世界/区块铺满/飞行双路径。`go test -run TestFakeClient ./internal/server/`。
- **区块只加载出生点修复**：sendChunk 忽略 ClientCacheStatus 一律全量内联（blob 握手在部分真机不可靠）。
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
- 区块：SubChunkVersion9；头[9][层数][绝对Y索引=数组索引-4]；network 调色板头 bits<<1|1；均匀单entry头0x01+zigzag值(无计数)。**索引位序磁盘与网络都是 x<<8|z<<4|y（XZY，y最快），与 dragonfly 逐字节 cmp 一致（黄金对照法：/tmp/dfcheck/flatgen 生成参考字节 diff）**。位数{0,1,2,3,4,5,6,8,16}，3/5/6 末尾补1空字。**群系 network 调色板也用 zigzag varint32**。主世界 24 子chunk [-64,320)，客户端按整维度高度读群系，少发越界崩。调色板项序无关紧要（air居首只是对齐dragonfly）。
- **StartGame 必须发数据驱动方块表（真机根因！缺则方块runtimeID表错乱、地形渲染成竖直墙/火/砖）**：Blocks段=varuint32计数+每项BlockEntry(String名+NetworkLittleEndian NBT组件)，固化 data_driven_blocks.nbt（98项，internal/protocol/datadriven.go）。dragonfly StartGame Blocks=98，我方曾发0→渲染墙；补发后真机平整。对照抓包 /tmp/df-006-11.bin 逐字段比定位。
- **区块下发路径按客户端缓存开关分流（真机日志实证）**：ClientCacheStatus129 告知缓存开关。缓存关→**全量内联 LevelChunk**(SubChunkCount=24+全部子区块+群系+边界0, CacheEnabled=false)，客户端不发SubChunkRequest；缓存开→blob路径：LevelChunk(SubChunkCount=0,SubChunkLimit,BlobHashes=[群系xxhash],CacheEnabled=true)+SubChunkRequest175→SubChunk174(条目带BlobHash)+ClientCacheBlobStatus135→ClientCacheMissResponse136发数据。**blob哈希必须xxHash64**（客户端重算校验，internal/world/xxhash.go，与cespare逐向量一致；FNV会被丢弃）。SubChunkPos=3×定宽小端int32（非varint）。SubChunk条目=偏移3×int8+uint8结果(1成功/6全空气)+可选负载+uint8高度图类型+可选高度图(HasData=16行varuint32(16)+16×int8)+渲染高度图+可选blobhash。
- 磁盘调色板：头 bits<<1（network位0）；均匀 bits0 无字无计数1项；否则索引字(定宽LE)+uint32LE计数+项。方块项=定宽小端NBT{name,states,version}；群系项=uint32LE vanilla ID。写回区块版本键','=42；完成键**'6'(0x36)=uint32LE 2**；3D群系键**'+'(0x2b)=512字节高度图+24群系存储**（旧记忆把'+'当finalisation是错的）。子区块键=x int32LE+z int32LE+'/'+绝对Y(int8)。
- NBT 三模式（internal/nbt）：BigEndian定宽大端、LittleEndian定宽小端（level.dat/磁盘方块项）、NetworkLittleEndian变长（int32/int64=zigzag varint、字符串长度与数组/列表计数=varint、int16/float/double仍定宽LE）。**block_states.nbt 是 NetworkLittleEndian**（gophertunnel 默认），第N个compound的runtimeID=N。level.dat=8字节头(版本10 int32LE+长度int32LE)+小端NBT。
- 方块注册表（internal/block）：固化 block_states.nbt（23960项）；runtimeID↔(name,states) 哈希映射（键排序+uint8字节/int32四字节LE/string原样）；缺字段用该name首个状态默认值补齐。air18894 stone3317 dirt14825 grass_block16313 bedrock19770。
- 群系：完整表固化 internal/protocol/data/biome_definitions.bin（89群系，dragonfly抓包）。vanilla群系 BiomeID=-1，**客户端按名字匹配内置ID**（列表下标≠vanilla ID，39/89不符），故网络群系调色板直接用磁盘读出的 vanilla ID 即可，无需映射。plains=1。
- 超平坦（dragonfly 预设[草,泥土,泥土,基岩]）：地形在数组索引0=绝对Y-64基岩/-63,-62泥土/-61草；出生 y-60。vanilla runtimeID：air18894 stone3317 dirt14825 grass16313 bedrock19770；plains biome1。
- NetworkChunkPublisherUpdate 半径单位=**方块**=chunkRadius<<4。
- 能力：RequestAbility 用索引枚举(Flying=9)；UpdateAbilities 用位掩码。创造 base=0xD3F，飞行+0x200=0xF3F；生存0x3F 冒险0x3C 旁观base0x3F+额外旁观层。AbilityLayer=uint16Type+uint32Abilities+uint32Values+3×float32。
- 飞行双路径：RequestAbility(184) + PlayerAuthInput 偏移32 稀疏标志列表(varuint32计数+zigzag索引) StartFlying42/StopFlying43。
- UpdatePlayerGameType151=varint32+varint64(zigzag)+varuint64。SetPlayerGameType62=varint32。
- Text：系统消息结尾有 FilteredMessage 可选bool(0)；客户端聊天=TextTypeChat(1)，/命令走聊天。
- **PlayerList63 坑**：action=varuint32 variant(1=add)+uint8 legacy(0) 两字节；Skin 结构 gophertunnel v1.63 与 1.26.60 不符（invalid enum value），**暂移除**，见看板#15。
- StartGame 尾四 string=ServerID/ScenarioID/WorldID/OwnerID；**WorldID 必须非空且随版本变化**，否则客户端缓存旧世界不刷新地形。
- 完整 vanilla 注册表固化在 `internal/protocol/data/*.bin`（go:embed）：item_registry/creative_content/crafting_data/trim_data/biome_definitions，源自 dragonfly 抓包；block_states.nbt 在 `internal/block/data/`。
- 方块挖放（#19，客户端预测+服务端校验）：走 InventoryTransaction20。负载=varint32 LegacyRequestID+bool hasLegacy(+legacy slots)+varuint32 txType+varuint32动作数+动作列表+交易数据。动作=varuint32源+可选int8窗口+可选varuint32标志+varuint32槽+2×ItemInstance。ItemInstance=int16网络ID+uint16数量+varuint32元数据+bool hasNetID(+varint32)+varuint32方块runtimeID+**varuint32长度前缀用户数据(整段可跳过)**。UseItem(txType2)数据=varint32动作(0点击方块/1空气/2挖掘)+uint8触发+BlockPos+**uint8面**(非varint)+varint32快捷槽+uint8手+ItemInstance手持+2×vec3+varuint32被点方块RID+uint8预测+uint8冷却。放置位=被点pos+面偏移(0=-Y1=+Y2=-Z3=+Z4=-X5=+X)。UpdateBlock21=BlockPos+varuint32新RID+varuint32标志(2=网络)+varuint32层。解析器在 internal/protocol/transaction.go，经 gophertunnel 向量交叉验证。

## 5. 验证方法（核心工具，仓库外）
- oracle `/tmp/worldcheck`（gophertunnel v1.63.0，GOPROXY=off）：`try(file, &packet.X{})` 逐包解码报 consumed N/M。main.go 用 `try("/tmp/xx.bin",&packet.X{})` 签名。
- 生成 .bin：仓库内临时 `tmpdump`（import `gougomc/core/internal/protocol`，go run 后 rm -rf）。
- dragonfly 对照 `/tmp/dfcheck`（已停）；抓包 `/tmp/df-packets.bin` + 逐包 `/tmp/df-NNN-ID.bin`，用 `dumpread.py` 读。
- 真机：Mac BlueStacks（adb `/Applications/BlueStacks.app/Contents/MacOS/hd-adb connect 127.0.0.1:5555`，无root）1.26.60；手机192.168.31.81 1.26.62。APK `/Users/gouxiaodou/Downloads/Minecraft PE 1.26.62.1 v8a.apk`；BDS `/Users/gouxiaodou/Downloads/bedrock-server-1`。
- 客户端违规包=156，Marshal=varint32 Type+Severity+PacketID+String，可解出 offending PacketID 定位坏包。

## 6. 已验证死路（别再试）
pkill、tcpdump、后台化重建链、Go锁重入、等客户端回退UDP RakNet、BlueStacks NAT UDP（RakNet19133不可达/NetherNet TCP可达）、adb root、读crash dmp。

## 7. 看板与待办
已完成#1-#14、#16、#17、#18(自研LevelDB引擎)、#19(方块挖/放服务器权威，真机待验)、#21(世界加载/持久化接入自研LevelDB，真实存档全管线验证)。待办：#15 PlayerList皮肤兼容；#20 背包/容器权威；方块掉落物；正常地形生成器；令牌签发方校验；实体/AI/红石/维度（见 README 分组路线图）；CORDPE 跨服代理（独立项目）。

## 8. 自研 LevelDB（internal/world/leveldb，标准库）
- 目标：读/写 BDS/vanilla 世界存档，替代 dragonfly 的第三方 goleveldb。
- 已实现：varint32/64、CRC32c 掩码、raw-snappy 解压、32KB WAL 记录读取(full/first/middle/last)、SSTable 读/写(前缀压缩+restart+index+footer magic 0xdb4775248b80fb57)、VersionEdit/MANIFEST(含tag5/tag9)/CURRENT、DB Open/Put/Get/Close/Iterate、memtable 刷写。
- **块压缩类型**：0=none 1=snappy 2=zlib 4=Mojang raw-deflate（compress/flate）。真实 BDS 用 4。
- internalKey=user_key+8B LE(seq<<8|type)，type1=value 0=del。
- 真实样本：`/Users/gouxiaodou/Downloads/_2026-11-27@21-06-49`（db/ 000017/18.ldb+MANIFEST-000020）；副本 `/tmp/bds-real`。读出78209键、~local_player 731B。BlueStacks 无root读不了客户端存档（Structure needs cleaning）。
- 子区块键：x int32LE+z int32LE+dim byte(主世界省略)+'/'(0x2f)+绝对Y(int8)；版本','(0x2c)=42；**完成键'6'(0x36)=uint32LE 2**；**3D群系'+'(0x2b)=512高度图+24群系存储**；'~local_player'。（旧记忆误把'+'当finalisation，已纠正。）
- 已接入(#21完成)：internal/world 提供器读 level.dat(版本10头+小端NBT)取出生点/世界名、解码子区块1/8/9与群系、缺失生成超平坦、挖放写回版本9；-world 旗标默认 data/world。真实世界「忆江南」(出生8,97,8)全管线 oracle 47点0失败。副本 /tmp/gougo-realworld。
- 下一步：#20 背包/容器权威、方块掉落物、正常地形生成器（噪声/洞穴/矿物/结构）、多世界管理、光照/天气。

## 9. 玩家可见性（#15/#26，对照 dragonfly/gophertunnel）
- **PlayerList(63) add 条目**精确布局（oracle v1.63 全量通过 16535/16535）：varuint32条目数 + [varuint32 variant(1=add)+uint8 legacy(0)+UUID16+varint64 uniqueID+str名字+str XUID+str PlayFabID+str PlatformChatID+int32LE BuildPlatform+Skin+bool Teacher/Host/SubClient+BEARGB PlayerColour]。remove=variant0+legacy0+UUID。
- **Skin** 宽度/高度为 **小端 uint32**（非大端）；SkinData 必须 W*H*4；Trusted="true"；几何用 `geometry.humanoid.custom` 资源补丁。编码在 internal/protocol/player.go putSkin。
- **AddPlayer(12)** 顺序：UUID+str名字+varuint64 runtimeID+str PlatformChatID+pos3f+pitch/yaw/headYaw+ItemInstance手持+varint32 GameType+EntityMetadata(varuint32计数,可0)+EntityProperties(**两个**varuint32:int/float)+AbilityData(varint64 uniqueID+uint8 perm+uint8 cmdperm+varuint32层数)+EntityLinks(varuint32)+bool PassengerOfBlock+str DeviceID+int32 BuildPlatform。**前提：UUID 须先在 PlayerList**。AddPlayer 尾部与 2225 真机兼容性待复核（#25/#26）。
- 接线：hub.add 分配 worldPlayerID；playWorld 开头 announcePresence 双向交换 PlayerList+AddPlayer，defer broadcastDeparture 发 RemoveActor(14)+PlayerList remove。跨会话读 pos/gameMode 用 stateMu 快照（snapshot/setPos/storeGameMode）防 race。
- 回归：TestFakeClientPlayerVisibility（B 进世界后 A 收到 PlayerList+AddPlayer）。testclient 新增 PlayersAdded/PlayersRemoved/PlayerListAdds 计数与 PresenceStats()。
- **移动广播**：MovePlayer(19) Normal 模式=runtimeID+pos3f+pitch/yaw/headYaw+uint8 Mode(0)+bool OnGround+varuint64 ridden+bool 无TeleportData+varuint64 tick（MovePlayerNormalBody）。playWorld 每帧 broadcastMove，位移>0.05 格才发（节流，字段仅本 goroutine 访问）。回归 TestFakeClientMoveBroadcast（a.MoveSeen()）。
- **掉落物拾取闭环**：spawnDrop 时 worldHub.addDrop 登记{pos,itemID}；playWorld 每帧 tryPickup(pos) 用 hub.pickupNear(pos,2.0) 取出并删除附近掉落物（返回 dropPick{runtimeID,itemID}），对每个广播 TakeItemActor(17)=varuint64物品ID+varuint64拾取者ID 与 RemoveActor(14)，并 addItem 入背包+syncInventory。回归 TestFakeClientBlockPickup（c.TakeCount()）。
- **背包权威(#20 部分)**：Session.inventory []protocol.InvSlot 36 槽(0-8快捷栏+9-35主背包)，enterWorld 初始化。addItem 优先合并同种<64 否则空槽(顺序0-35)。syncInventory 发 InventoryContent(49) 窗口0=InventoryContentItemsBody(0,inventory)（varuint窗口+varuint槽数+逐槽ItemInstance+容器0,0+StorageItem）。回归 TestFakeClientPickupInventory（c.HotbarFirst()==3 泥土）。**未做：容器/箱子、客户端 ItemStackRequest 移动权威、经验**。
- **/give /clear 命令**：/give <物品名>[数量] 经 ItemNetworkID 解析(自动补 minecraft: 前缀)→循环 addItem→syncInventory；/clear 全槽置零+syncInventory。回归 TestFakeClientGiveClear。注意：新命令未加入固化 AvailableCommands 表，真机可能需经聊天框 "/" 触发（handleText 也路由命令）。
- **客户端丢弃权威**：ParseItemStackRequest 解出 Drop(3)/Destroy(4)/Consume(5) 动作{Container,Slot,Count,Spawn}；handleItemStackRequest 对容器0槽位按服务器库存扣减(不信任客户端网络ID)，Spawn(Drop) 时 spawnItemDrop 在 s.pos 生成掉落物+登记 hub，再 syncInventory+回 ItemStackResponse OK。回归 TestFakeClientDropItem（testclient.ItemStackDrop）。**Take/Place/Swap 仍接受客户端预测未镜像到服务器库存（拖拽权威未做）**。