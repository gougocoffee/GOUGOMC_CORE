package server

import (
	"bytes"
	"testing"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/wire"
)

func TestNegotiateResourcePacks(t *testing.T) {
	serverPipe, clientPipe := newPipe()
	s := &Session{conn: serverPipe, codec: batch.New(), logf: func(string, ...any) {}, remote: pipeAddr{}}
	client := batch.New()

	send := func(id uint32, body []byte) {
		p := wire.PutHeader(nil, id, 0, 0)
		p = append(p, body...)
		enc, err := client.Encode([][]byte{p})
		if err != nil {
			t.Fatal(err)
		}
		clientPipe.toServer <- enc
	}
	expect := func(wantID uint32) []byte {
		enc := <-clientPipe.toClient
		pkts, err := client.Decode(enc)
		if err != nil {
			t.Fatal(err)
		}
		id, sender, target, body, err := wire.Header(pkts[0])
		if err != nil || sender != 0 || target != 0 {
			t.Fatalf("包头: %v", err)
		}
		if id != wantID {
			t.Fatalf("期望包 %d，实得 %d", wantID, id)
		}
		return body
	}

	done := make(chan error, 1)
	go func() { done <- s.negotiateResourcePacks() }()

	info := expect(packetResourcePacksInfo)
	if len(info) != 22 || !bytes.Equal(info[:20], make([]byte, 20)) {
		t.Fatalf("空资源包信息布局不对: % x", info)
	}
	send(packetClientCacheStatus, []byte{1})
	resp := wire.PutUint32(nil, packResponseAllPacksDownloaded)
	resp = wire.PutString(resp, "downloadingfinished")
	send(packetResourcePackClientResponse, resp)
	stack := expect(packetResourcePackStack)
	if stack[0] != 0 || stack[1] != 0 {
		t.Fatalf("堆叠开头应为不强制+空列表: % x", stack[:4])
	}
	resp = wire.PutUint32(nil, packResponseCompleted)
	resp = wire.PutString(resp, "resourcepackstackfinished")
	send(packetResourcePackClientResponse, resp)
	if err := <-done; err != nil {
		t.Fatalf("协商应成功: %v", err)
	}
}

func TestNegotiateResourcePacksRefused(t *testing.T) {
	serverPipe, clientPipe := newPipe()
	s := &Session{conn: serverPipe, codec: batch.New(), logf: func(string, ...any) {}, remote: pipeAddr{}}
	client := batch.New()
	done := make(chan error, 1)
	go func() { done <- s.negotiateResourcePacks() }()
	<-clientPipe.toClient // info
	resp := wire.PutUint32(nil, packResponseRefused)
	resp = wire.PutString(resp, "cancel")
	p := wire.PutHeader(nil, packetResourcePackClientResponse, 0, 0)
	p = append(p, resp...)
	enc, err := client.Encode([][]byte{p})
	if err != nil {
		t.Fatal(err)
	}
	clientPipe.toServer <- enc
	if err := <-done; err == nil {
		t.Fatal("客户端拒绝时协商应报错")
	}
}
