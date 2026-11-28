package server

import "sync"

// hub 维护当前在线会话，用于跨会话广播（共享世界编辑/聊天）。
// 每个会话的 send 自带 IO 锁，故广播可安全地并发写入其他会话。
type hub struct {
	mu sync.Mutex
	m  map[*Session]bool
}

var worldHub = &hub{m: map[*Session]bool{}}

func (h *hub) add(s *Session) {
	h.mu.Lock()
	h.m[s] = true
	h.mu.Unlock()
}

func (h *hub) remove(s *Session) {
	h.mu.Lock()
	delete(h.m, s)
	h.mu.Unlock()
}

// broadcastExcept 向除 src 外的所有会话发送一个包。
func (h *hub) broadcastExcept(src *Session, id uint32, body []byte) {
	h.mu.Lock()
	targets := make([]*Session, 0, len(h.m))
	for s := range h.m {
		if s != src {
			targets = append(targets, s)
		}
	}
	h.mu.Unlock()
	for _, s := range targets {
		_ = s.send(id, body)
	}
}

// count 返回在线会话数。
func (h *hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.m)
}
