package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBotUsernameLookup(t *testing.T) {
	for _, tc := range []struct {
		name, fallback, response, want string
	}{
		{"getMe не прошёл", " @Reserve_bot ", `{"ok":false}`, "Reserve_bot"},
		{"getMe успешен", "Reserve_bot", `{"ok":true,"result":{"username":"Actual_bot"}}`, "Actual_bot"},
		{"без имени", "", `{"ok":false}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				fmt.Fprint(w, tc.response)
			}))
			defer server.Close()
			t.Setenv("TELEGRAM_API_BASE", server.URL)
			t.Setenv("TELEGRAM_PROXY", "")
			t.Setenv("TELEGRAM_BOT_USERNAME", tc.fallback)
			lookup := newBotUsernameLookup("test-token")
			for i := 0; i < 2; i++ {
				if got := lookup(t.Context()); got != tc.want {
					t.Fatalf("имя бота: %q, ожидалось %q", got, tc.want)
				}
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("запросов getMe: %d, ожидался один", got)
			}
		})
	}
}

func TestConfigBotUsername(t *testing.T) {
	dsn := os.Getenv("SAWMILL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("задайте SAWMILL_TEST_DATABASE_URL для интеграционного теста")
	}
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config, err := pgxpool.ParseConfig(dsn)
	check(err)
	schema := fmt.Sprintf("config_test_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, config)
	check(err)
	defer db.Close()
	exec := func(sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		check(err)
	}
	exec("CREATE SCHEMA " + schema)
	defer func() {
		_, err := db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		check(err)
	}()
	files, err := filepath.Glob("../../../migrations/*.up.sql")
	check(err)
	for _, path := range files {
		sql, err := os.ReadFile(path)
		check(err)
		exec(string(sql))
	}
	exec(`INSERT INTO users (username,display_name,password_hash) VALUES
		('chief','Руководитель','-'), ('platform','Администратор','-');
		INSERT INTO organization_members (organization_id,user_id,role) VALUES (1,1,'manager')`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"ok":false}`)
	}))
	defer server.Close()
	t.Setenv("JWT_SECRET", "test-secret")
	t.Setenv("TELEGRAM_BOT_TOKEN", "test-token")
	t.Setenv("TELEGRAM_API_BASE", server.URL)
	t.Setenv("TELEGRAM_PROXY", "")
	t.Setenv("TELEGRAM_BOT_USERNAME", "Reserve_bot")
	t.Setenv("SUPER_ADMIN_IDS", "")
	router := NewRouter(db)
	for _, tc := range []struct {
		path string
		user int64
	}{
		{"/api/v1/config", 1},
		{"/api/v1/admin/overview", 2},
	} {
		token, err := generateToken(&Claims{UserID: tc.user}, []byte("test-secret"), time.Hour)
		check(err)
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d: %s", tc.path, w.Code, w.Body.String())
		}
		var result struct {
			BotUsername string `json:"bot_username"`
		}
		check(json.Unmarshal(w.Body.Bytes(), &result))
		if result.BotUsername != "Reserve_bot" {
			t.Fatalf("%s: имя бота %q", tc.path, result.BotUsername)
		}
	}
}
