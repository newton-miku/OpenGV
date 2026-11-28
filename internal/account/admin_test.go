package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestAdminLoginAndConfig 验证登录、获取配置、保存配置、登出的完整流程
func TestAdminLoginAndConfig(t *testing.T) {
	digest := sha256.Sum256([]byte("password123"))
	s := &Server{
		adminUser:        "admin",
		adminPassword:    digest[:],
		adminSessions:    make(map[adminSessionKey]adminSession),
		adminSessionsTTL: 1 * time.Hour,
		runtime: runtimeConfigStore{
			config: ClientConfig{
				Revision: 1,
				ICE: RuntimeICEConfig{
					STUNURLs: []string{"stun:primary.example.com:3478"},
				},
			},
		},
		now: time.Now,
		mux: http.NewServeMux(),
		mu:  sync.RWMutex{},
	}

	// 注册路由
	s.mux.HandleFunc("POST /v1/admin/login", s.adminLogin)
	s.mux.HandleFunc("POST /v1/admin/logout", s.adminLogout)
	s.mux.HandleFunc("GET /v1/admin/config", s.adminGetConfig)
	s.mux.HandleFunc("PUT /v1/admin/config", s.adminPutConfig)

	// 测试 1: 登录失败（错误密码）
	t.Run("login_fail_wrong_password", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/v1/admin/login", bytes.NewReader([]byte(`{"Username":"admin","Password":"wrongpass"}`)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d", w.Code)
		}
	})

	// 测试 2: 登录成功
	var token string
	var expiresAt time.Time
	t.Run("login_success", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/v1/admin/login", bytes.NewReader([]byte(`{"Username":"admin","Password":"password123"}`)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", w.Code)
		}
		var resp AdminLoginResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse response: %v", err)
		}
		token = resp.Token
		expiresAt = resp.ExpiresAt
		if token == "" {
			t.Fatal("token is empty")
		}
		if expiresAt.IsZero() {
			t.Fatal("expiresAt is zero")
		}
	})

	// 测试 3: 获取配置（无 token）- 应失败
	t.Run("get_config_no_token", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/v1/admin/config", nil)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d", w.Code)
		}
	})

	// 测试 4: 获取配置（有效 token）
	t.Run("get_config_with_token", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/v1/admin/config", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", w.Code)
		}
	})

	// 测试 5: 保存新配置
	newConfig := map[string]interface{}{
		"STUNURLs": []string{
			"stun:123.139.125.242:2480",
			"stun:123.139.125.244:2580",
			"stun:123.139.125.254:2580",
			"stun:117.34.85.30:2581",
		},
	}
	t.Run("put_config_save", func(t *testing.T) {
		body, _ := json.Marshal(newConfig)
		req := httptest.NewRequest("PUT", "/v1/admin/config", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("expected 200, got %d, response: %s", w.Code, w.Body.String())
		}
	})

	// 测试 6: 验证配置已保存
	t.Run("verify_config_saved", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/v1/admin/config", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var resp adminConfigResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse response: %v", err)
		}
		if len(resp.ClientConfig.ICE.STUNURLs) != 4 {
			t.Errorf("expected 4 STUN URLs, got %d", len(resp.ClientConfig.ICE.STUNURLs))
		}
	})

	// 测试 7: 登出
	t.Run("logout", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/v1/admin/logout", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", w.Code)
		}
	})

	// 测试 8: 登出后 token 失效
	t.Run("token_invalid_after_logout", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/v1/admin/config", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("expected 401 after logout, got %d", w.Code)
		}
	})
}
