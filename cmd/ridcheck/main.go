package main

import (
	"fmt"

	"gougomc/core/internal/block"
)

func main() {
	st, ok := block.RuntimeIDToState(16313)
	if ok {
		fmt.Printf("rid=16313 → %s\n", st.Name)
	} else {
		fmt.Println("rid=16313 → 不在注册表里！")
	}
	gid, ok := block.StateToRuntimeID("minecraft:grass_block", nil)
	fmt.Printf("grass_block(默认状态) → rid=%d (ok=%v)\n", gid, ok)
	for _, n := range []string{"minecraft:air", "minecraft:bedrock", "minecraft:dirt"} {
		id, ok := block.StateToRuntimeID(n, nil)
		fmt.Printf("%-20s → rid=%d (ok=%v)\n", n, id, ok)
	}
	fmt.Println("注册表总状态数:", block.Count())
	fmt.Println("loadErr:", block.Err())
}
