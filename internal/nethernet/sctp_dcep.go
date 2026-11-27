package nethernet

import (
	"encoding/binary"
	"errors"
)

// DCEP（RFC 8832）：数据通道在 SCTP 流上用 PPID 50 交换 OPEN/ACK。
const (
	dcepOpen = 0x03
	dcepAck  = 0x02
)

// parseDCEPOpen 解析 DATA_CHANNEL_OPEN：类型 1、通道类型 1、可靠性参数 4、优先级 2、
// 标签长 2、协议长 2、标签、协议。
func parseDCEPOpen(b []byte) (*SCTPChannel, error) {
	if len(b) < 12 || b[0] != dcepOpen {
		return nil, errors.New("DCEP OPEN 格式不对")
	}
	ch := &SCTPChannel{
		ChannelType: b[1],
		Reliability: binary.BigEndian.Uint32(b[2:6]),
		Priority:    binary.BigEndian.Uint16(b[6:8]),
	}
	ll := int(binary.BigEndian.Uint16(b[8:10]))
	pl := int(binary.BigEndian.Uint16(b[10:12]))
	if len(b) < 12+ll+pl {
		return nil, errors.New("DCEP OPEN 长度不够")
	}
	ch.Label = string(b[12 : 12+ll])
	ch.Protocol = string(b[12+ll : 12+ll+pl])
	return ch, nil
}
