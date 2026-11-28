package protocol

import _ "embed"

// 完整 vanilla 注册表负载，固化自参考实现（dragonfly/BDS 同源 vanilla 数据）
// 的一次性抓包，非运行时第三方依赖。go:embed 为标准库能力。
// 这些字节即对应数据包的完整负载，直接整段下发即可。

//go:embed data/item_registry.bin
var itemRegistryData []byte

//go:embed data/creative_content.bin
var creativeContentData []byte

//go:embed data/crafting_data.bin
var craftingData []byte

//go:embed data/trim_data.bin
var trimData []byte

//go:embed data/biome_definitions.bin
var biomeDefinitionData []byte
