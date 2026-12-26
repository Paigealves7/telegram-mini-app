package http

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
	"telegram-mini-app/internal/service"
	"telegram-mini-app/pkg/telegram"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"
)

func NewRouter(db *pgxpool.Pool) http.Handler {
	return NewRouterWithBackups(db, nil)
}

var botUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func newBotUsernameLookup(botToken string) func(context.Context) string {
	fallback := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@")
	if !botUsernamePattern.MatchString(fallback) {
		fallback = ""
	}
	var mu sync.Mutex
	var username string
	var retryAt time.Time
	return func(ctx context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		if username != "" || time.Now().Before(retryAt) {
			return username
		}
		name, err := telegram.BotUsername(ctx, botToken)
		if err != nil {
			log.Printf("ВНИМАНИЕ: токен бота не прошёл проверку getMe: %v", err)
		} else if botUsernamePattern.MatchString(name) {
			username = name
			log.Printf("Telegram: токен принадлежит боту @%s (длина токена: %d)", username, len(botToken))
			return username
		}
		username = fallback
		// При отсутствии имени повторяем getMe при следующих запросах настроек, не чаще раза в 30 секунд.
		retryAt = time.Now().Add(30 * time.Second)
		return username
	}
}

func NewRouterWithBackups(db *pgxpool.Pool, backups *service.BackupService) http.Handler {
	// 1. Читаем секреты ОДИН раз при старте
	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		log.Fatal("Критическая ошибка: JWT_SECRET не задан в переменных окружения")
	}

	botToken := strings.Trim(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")), "\"'")
	if botToken == "" {
		log.Fatal("Критическая ошибка: TELEGRAM_BOT_TOKEN не задан в переменных окружения")
	}

	// Диагностика: какому боту принадлежит токен. Сравни с ботом, через который открываешь Mini App.
	botUsername := newBotUsernameLookup(botToken)
	botUsername(context.Background())
	return buildRouter(db, backups, jwtSecret, botToken, botUsername)
}

func buildRouter(db *pgxpool.Pool, backups *service.BackupService, jwtSecret, botToken string, botUsername func(context.Context) string) http.Handler {
	startedAt := time.Now()

	r := chi.NewRouter()

	r.Use(accessLog)
	r.Use(securityHeaders)
	r.Use(middleware.Recoverer)

	// Приложение и API живут на одном адресе, поэтому CORS нужен только для явно разрешённых сайтов.
	// Токен передаётся заголовком, куки не используются, поэтому AllowCredentials выключен.
	corsOpts := cors.Options{
		AllowedMethods: []string{"POST", "GET", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "X-Organization-ID"},
		MaxAge:         300,
	}
	if origins := corsOrigins(); len(origins) > 0 {
		corsOpts.AllowedOrigins = origins
	} else {
		corsOpts.AllowedOrigins = []string{"https://cors-disabled.invalid"} // пустой список библиотека трактует как «разрешить всем»
	}
	r.Use(cors.Handler(corsOpts))

	repo := repository.NewRepository(db)

	// Подключаем слой Service
	botService := service.NewBotService(botToken, repo)
	salesService := service.NewSalesService(repo)
	orderService := service.NewOrderService(repo, salesService, botService)
	pdfService := service.NewPDFService(repo, jwtSecret)

	// 2. Прокидываем секреты и зависимости в хендлеры
	dictHandler := NewDictHandler(repo)
	authHandler := NewAuthHandler(repo, jwtSecret)
	arrivalHandler := NewArrivalHandler(repo)
	sawingHandler := NewSawingHandler(repo)
	poles := PoleHandler{repo: repo}

	// В SalesHandler теперь передаем Service, а не Repo
	salesHandler := NewSalesHandler(salesService, repo)

	orderHandler := NewOrderHandler(repo, orderService, pdfService, botService)
	tgAuthHandler := NewTelegramAuthHandler(repo, botToken, jwtSecret)
	// Лимиты по IP клиента (см. client_ip.go). Значения подобраны так, чтобы бригада за одним IP не мешала друг другу.
	loginLimiter := NewRateLimiter(5, 5) // вход по паролю: 5 попыток подряд, затем 1 в 12 секунд (защита от подбора)
	inviteLimiter := NewRateLimiter(10, 5)
	tgLimiter := NewRateLimiter(60, 30)     // вход через Telegram: сотрудники за одним Wi-Fi
	pdfLimiter := NewRateLimiter(30, 15)    // сборка накладных нагружает процессор
	apiLimiter := NewRateLimiter(1200, 300) // общий потолок на один IP
	boardHandler := NewBoardHandler(repo)
	logHandler := NewLogHandler(repo)
	statsHandler := NewStatsHandler(repo)
	staffHandler := NewStaffHandler(repo)
	paymentHandler := NewPaymentHandler(repo)
	stockHandler := NewStockHandler(repo)
	firewoodHandler := NewFirewoodHandler(repo)

	r.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(r.Context()); err != nil {
			http.Error(w, "База данных недоступна", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK! Сервер и БД работают."))
	})

	workDir, err := os.Getwd()
	if err != nil {
		log.Printf("ошибка получения рабочей директории: %v", err)
	}
	webDir := filepath.Join(workDir, "web")
	fileServer := http.FileServer(http.Dir(webDir))
	serveAdmin := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join(webDir, "admin.html"))
	}
	r.Get("/admin", serveAdmin)
	r.Head("/admin", serveAdmin)
	r.Get("/admin/", serveAdmin)
	r.Head("/admin/", serveAdmin)

	// Проверки состояния для Docker, nginx и мониторинга (без авторизации, ответ «ok»).
	healthHandler := NewHealthHandler(repo)
	healthLimiter := NewRateLimiter(120, 60)
	r.Get("/healthz", healthHandler.Live)
	r.Head("/healthz", healthHandler.Live)
	r.Get("/readyz", healthLimiter.Middleware(healthHandler.Ready))
	r.Head("/readyz", healthLimiter.Middleware(healthHandler.Ready))

	// Публичные ссылки на накладные (подписанные, живут 10 минут): без них файл не скачать в Telegram.
	r.Get("/files/pdf/{token}/{name}", pdfLimiter.Middleware(orderHandler.ServePDF))
	r.Head("/files/pdf/{token}/{name}", pdfLimiter.Middleware(orderHandler.ServePDF))

	r.Get("/*", func(w http.ResponseWriter, r *http.Request) {
		// Telegram WebView агрессивно кеширует страницу. no-cache заставляет его сверяться
		// с сервером (ETag/Last-Modified) при каждом открытии, а не показывать старую версию.
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			http.Error(w, "маршрут не найден", http.StatusNotFound) // неизвестный адрес API не должен отдавать страницу приложения
			return
		}
		filePath := filepath.Join(webDir, filepath.Clean(r.URL.Path))
		info, err := os.Stat(filePath)

		if err != nil || info.IsDir() {
			http.ServeFile(w, r, filepath.Join(webDir, "index.html"))
			return
		}
		fileServer.ServeHTTP(w, r)
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(apiLimiter.Wrap)
		r.Use(limitBody)

		r.Route("/auth", func(r chi.Router) {
			r.Post("/login", loginLimiter.Middleware(authHandler.Login))
			r.Post("/register-invite", loginLimiter.Middleware(authHandler.RegisterInvite))
			r.Post("/telegram", tgLimiter.Middleware(tgAuthHandler.LoginViaTelegram))
		})

		r.Group(func(r chi.Router) {
			// 3. Прокидываем секрет в Middleware
			r.Use(AuthMiddleware(jwtSecret))
			r.Use(RefreshUser(repo))
			r.Get("/config", ConfigHandler(repo, botUsername))
			organizations := OrganizationHandler{repo: repo}
			r.Post("/invites/accept", inviteLimiter.Middleware(organizations.AcceptInvite))
			adminOrganizations := r.With(RequireSuperAdmin)
			adminOrganizations.Get("/admin/overview", platformOverview(repo, db, startedAt, botUsername, backups))
			adminOrganizations.Get("/admin/backups", backupStatus(backups))
			adminOrganizations.Post("/admin/backups", backupStatus(backups))
			adminOrganizations.Get("/admin/backups/latest", downloadBackup(backups))
			adminOrganizations.Get("/admin/organizations", organizations.List)
			adminOrganizations.Post("/admin/organizations", organizations.Create)
			adminOrganizations.Put("/admin/organizations/{id}", organizations.Update)
			adminOrganizations.Post("/admin/organizations/{id}/subscription", organizations.UpdateSubscription)
			adminOrganizations.Post("/admin/organizations/{id}/seed-demo", organizations.SeedDemo)
			adminOrganizations.Get("/admin/organizations/{id}/invites", organizations.ListAdminInvites)
			adminOrganizations.Post("/admin/organizations/{id}/invites", organizations.CreateAdminInvite)
			adminOrganizations.Delete("/admin/organizations/{id}/invites/{inviteID}", organizations.RevokeAdminInvite)
			adminOrganizations.Get("/admin/organizations/{id}/members", staffHandler.ListAdminMembers)
			adminOrganizations.Patch("/admin/organizations/{id}/members/{userID}", staffHandler.UpdateAdminMember)
			adminOrganizations.Post("/admin/organizations/{id}/users", staffHandler.CreateAdminWebUser)
			adminOrganizations.Put("/admin/organizations/{id}/users/{userID}/password", staffHandler.SetAdminWebPassword)
			adminOrganizations.Delete("/admin/organizations/{id}/users/{userID}", staffHandler.DeleteAdminMember)
			adminOrganizations.Post("/admin/organizations/{id}/reset-test-data", organizations.Reset)
			r = r.With(ResolveOrganization(repo), RequireRoles(domain.RoleManager, domain.RoleMaster, domain.RoleWorker))

			r.Get("/boards", boardHandler.GetList)
			r.Get("/logs", logHandler.GetList)
			r.Get("/poles", poles.Stock)
			r.Get("/pole-operations", poles.List)
			r.Post("/pole-operations", poles.Create)
			r.Get("/firewood/stock", firewoodHandler.GetStock)
			r.Get("/firewood/settings", firewoodHandler.GetSettings)
			r.Get("/firewood/processing", firewoodHandler.GetProcessing)
			r.Get("/contractors", dictHandler.GetContractors)

			r.Group(func(r chi.Router) {
				r.Use(RequireSuperAdmin)
				admin := AdminHandler{repo: repo}
				r.Post("/admin/reset-test-data", admin.ResetTestData)
				r.Delete("/orders/{id}", deleteOperation(repo.DeleteOrder))
				r.Delete("/arrivals/{id}", deleteOperation(repo.DeleteLogArrival))
				r.Delete("/firewood/arrivals/{id}", deleteOperation(repo.DeleteFirewoodArrival))
				r.Delete("/sawing/{id}", deleteOperation(repo.DeleteSawing))
				r.Delete("/pole-operations/{id}", deleteOperation(repo.DeletePoleOperation))
				r.Delete("/sales/{id}", deleteOperation(repo.DeleteSale))
				r.Put("/boards/{id}", admin.UpdateBoard)
				r.Put("/firewood/stock", admin.SetFirewoodStock)
			})

			r.Group(func(r chi.Router) {
				r.Use(RequireRoles(domain.RoleManager, domain.RoleMaster))
				r.Post("/contractors", dictHandler.CreateContractor)
				r.Get("/arrivals", arrivalHandler.GetList)
				r.Post("/arrivals", arrivalHandler.CreateArrival)
				r.Get("/board-receipts", boardHandler.ListReceipts)
				r.Post("/board-receipts", boardHandler.CreateReceipt)
				r.Get("/firewood/arrivals", firewoodHandler.GetArrivals)
				r.Post("/firewood/arrivals", firewoodHandler.CreateArrival)
				r.Get("/sales", salesHandler.GetList)
				r.Post("/sales", salesHandler.CreateSale)
				r.Get("/orders", orderHandler.GetOrders)
				r.Get("/orders/{id}", orderHandler.GetOrder)
				r.Post("/orders", orderHandler.CreateOrder)
				r.Put("/orders/{id}/items", orderHandler.PackOrder)
				r.Put("/orders/{id}/complete", orderHandler.CompleteOrder)
				r.Put("/orders/{id}/status", orderHandler.UpdateStatus)
				r.Get("/orders/{id}/payments", paymentHandler.List)
				r.Post("/orders/{id}/payments", paymentHandler.Add)
				r.Get("/debts", paymentHandler.Debts)
				r.Get("/orders/{id}/pdf", pdfLimiter.Middleware(orderHandler.DownloadPDF))
				r.Post("/orders/{id}/pdf/link", pdfLimiter.Middleware(orderHandler.PDFLink))
				r.Post("/orders/{id}/pdf/send", pdfLimiter.Middleware(orderHandler.PDFSend))
			})

			r.Group(func(r chi.Router) {
				r.Use(RequireRoles(domain.RoleManager, domain.RoleWorker))
				r.Get("/sawing", sawingHandler.GetList)
				r.Post("/sawing", sawingHandler.CreateSawing)
				r.Post("/firewood/processing", firewoodHandler.CreateProcessing)
			})

			r.Group(func(r chi.Router) {
				r.Use(RequireRoles(domain.RoleManager))
				r.Delete("/board-receipts/{id}", boardHandler.CancelReceipt)
				r.Get("/invites", organizations.ListInvites)
				r.Post("/invites", organizations.CreateInvite)
				r.Delete("/invites/{id}", organizations.RevokeInvite)
				r.Post("/firewood/settings", firewoodHandler.SetSettings)
				r.Delete("/firewood/processing/{id}", firewoodHandler.DeleteProcessing)
				r.Get("/statistics", statsHandler.GetSummary)
				r.Post("/users", authHandler.Register) // создание сотрудников: только менеджер
				r.Put("/contractors/{id}", dictHandler.UpdateContractor)
				r.Delete("/contractors/{id}", dictHandler.DeleteContractor)
				r.Delete("/payments/{id}", paymentHandler.Delete)
				r.Post("/stock/adjust", stockHandler.Adjust)
				r.Post("/poles/{id}/adjust", poles.Adjust)
				r.Get("/stock/adjustments", stockHandler.List)
				r.Get("/users", staffHandler.List)
				r.Delete("/users/{id}", staffHandler.Delete)
				r.Put("/users/{id}/role", staffHandler.SetRole)
				r.Put("/users/{id}/password", staffHandler.SetPassword)
			})
		})
	})

	return r
}

// corsOrigins: список сайтов, которым разрешён доступ к API из браузера (CORS_ORIGINS через запятую, иначе PUBLIC_URL).
func corsOrigins() []string {
	var out []string
	for _, v := range strings.Split(os.Getenv("CORS_ORIGINS"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		if u := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/"); u != "" {
			out = append(out, u)
		}
	}
	return out
}
