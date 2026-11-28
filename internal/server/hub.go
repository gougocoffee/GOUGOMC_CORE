package server

import "sync"

// hub 维护当前在线会话，用于跨会话广播（共享世界编辑/聊天）。
// 每个会话的 send 自带 IO 锁，故广播可安全地并发写入其他会话。
type hub struct {
	mu     sync.Mutex
	m      map[*Session]bool
	nextID uint64
}

var worldHub = &hub{m: map[*Session]bool{}, nextID: 1}

func (h *hub) add(s *Session) {
	h.mu.Lock()
	s.worldPlayerID = h.nextID
	h.nextID++
	h.m[s] = true
	h.mu.Unlock()
}

// others 返回除 src 外的会话快照（用于玩家互相可见）。
func (h *hub) others(src *Session) []*Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*Session, 0, len(h.m))
	for s := range h.m {
		if s != src {
			out = append(out, s)
		}
	}
	return out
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
