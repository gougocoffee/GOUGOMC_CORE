package nethernet

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPingStatus(t *testing.T) {
	e := NewEndpoint(nil)

	// 还没有设置状态时返回空正文和 200。
	rec := httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/join", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("未设置状态: 状态码 %d，正文 %q", rec.Code, rec.Body.String())
	}

	e.SetStatus(Status{ServerName: "GOUGOMC", Protocol: 2225, Version: "1.26.60", LevelName: "GOUGOMC_CORE",
		PlayerCount: 0, MaxPlayerCount: 20, GameType: GameTypeSurvival})
	rec = httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/join", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("状态码 %d，类型 %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	want := `{"name":"GOUGOMC","protocol":2225,"version":"1.26.60","level":"GOUGOMC_CORE","players":0,"maxPlayers":20,"gameType":0}`
	if got := rec.Body.String(); got != want {
		t.Fatalf("状态正文 = %s\n期望       %s", got, want)
	}
}

func TestPingStatusEscapesNames(t *testing.T) {
	e := NewEndpoint(nil)
	e.SetStatus(Status{ServerName: `苟豆"咖啡"\测试`})
	rec := httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/join", nil))
	// 应当是合法的 JSON，并且名字原样还原。
	var back Status
	if err := json.Unmarshal(rec.Body.Bytes(), &back); err != nil {
		t.Fatalf("正文不是合法 JSON: %v（%s）", err, rec.Body.String())
	}
	if back.ServerName != `苟豆"咖啡"\测试` {
		t.Fatalf("名称 = %q", back.ServerName)
	}
}

func TestOfferWithoutNegotiator(t *testing.T) {
	e := NewEndpoint(nil)
	req := httptest.NewRequest("POST", "/v1/join/123456789", strings.NewReader("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\n"))
	rec := httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("协商未实现时状态码应为 503，得到 %d", rec.Code)
	}
}

func TestOfferWithNegotiator(t *testing.T) {
	e := NewEndpoint(nil)
	var gotID string
	var gotOffer []byte
	e.SetNegotiate(func(networkID string, offer []byte) ([]byte, error) {
		gotID, gotOffer = networkID, offer
		return []byte("v=0\r\no=- 2 1 IN IP4 127.0.0.1\r\n"), nil
	})
	body := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns= \r\n"
	req := httptest.NewRequest("POST", "/v1/join/18446744073709551615", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/sdp" {
		t.Fatalf("状态码 %d，类型 %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(rec.Body.String(), "v=0\r\n") || strings.HasSuffix(rec.Body.String(), "\r\n") == false {
		t.Fatalf("应答正文 = %q", rec.Body.String())
	}
	if gotID != "18446744073709551615" || string(gotOffer) != body {
		t.Fatalf("协商函数收到 网络编号=%q 提议=%q", gotID, gotOffer)
	}
}

func TestOfferNegotiatorError(t *testing.T) {
	e := NewEndpoint(nil)
	e.SetNegotiate(func(string, []byte) ([]byte, error) { return nil, errors.New("坏提议") })
	rec := httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/join/1", strings.NewReader("v=0\r\n")))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("协商出错时状态码应为 500，得到 %d", rec.Code)
	}
}

func TestOfferRejectsBadRequests(t *testing.T) {
	e := NewEndpoint(nil)
	e.SetNegotiate(func(string, []byte) ([]byte, error) { return []byte("v=0\r\n"), nil })
	cases := map[string]struct {
		method, target string
		body           string
		code           int
	}{
		"网络编号不是数字": {"POST", "/v1/join/abc", "v=0\r\n", http.StatusBadRequest},
		"网络编号超出范围": {"POST", "/v1/join/18446744073709551616", "v=0\r\n", http.StatusBadRequest},
		"提议为空":     {"POST", "/v1/join/1", "", http.StatusBadRequest},
		"提议过大":     {"POST", "/v1/join/1", strings.Repeat("a", maxOfferBytes+1), http.StatusBadRequest},
		"方法不对":     {"PUT", "/v1/join/1", "v=0\r\n", http.StatusMethodNotAllowed},
		"GET 不带编号": {"GET", "/v1/join/1", "", http.StatusMethodNotAllowed},
		"路径不存在":    {"POST", "/v1/other", "v=0\r\n", http.StatusNotFound},
	}
	for name, c := range cases {
		req := httptest.NewRequest(c.method, c.target, strings.NewReader(c.body))
		rec := httptest.NewRecorder()
		e.Handler().ServeHTTP(rec, req)
		if rec.Code != c.code {
			t.Errorf("%s: 状态码 %d，期望 %d", name, rec.Code, c.code)
		}
	}
}

// TestOfferClosesConnection 确认应答要求客户端关闭连接，不复用。
func TestOfferClosesConnection(t *testing.T) {
	e := NewEndpoint(nil)
	rec := httptest.NewRecorder()
	e.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/join/1", strings.NewReader("v=0\r\n")))
	if rec.Header().Get("Connection") != "close" {
		t.Fatalf("Connection = %q", rec.Header().Get("Connection"))
	}
}
