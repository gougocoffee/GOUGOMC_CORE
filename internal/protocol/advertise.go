package protocol

import (
	"fmt"
	"strings"
)

// PongData 生成 UnconnectedPong 携带的公告串，客户端据此在服务器列表里显示名称、人数等信息。
//
// 字段以分号分隔：MCPE;名称;协议号;版本;在线;上限;GUID;副标题;游戏模式;1;端口;端口;0;0;
// 其中游戏模式后面那一位必须恰好是 1，否则客户端会丢弃整条公告。
func PongData(name string, online, max int, guid int64, subName, gameMode string, port uint16) []byte {
	s := fmt.Sprintf("MCPE;%s;%d;%s;%d;%d;%d;%s;%s;1;%d;%d;0;0;",
		clean(name), CurrentProtocol, CurrentVersion, online, max, guid,
		clean(subName), clean(gameMode), port, port)
	return []byte(s)
}

// clean 去掉会破坏公告串结构的分隔符与换行。
func clean(s string) string {
	s = strings.ReplaceAll(s, ";", ",")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
