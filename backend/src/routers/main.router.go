package routers

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"openward/src/controllers"
	"openward/src/db"
	"openward/src/metrics"
	"openward/src/middlewares"
	"openward/src/services"
	"openward/src/stats"
)

type TypeRouter struct {
	RouterMux        *http.ServeMux
	DB               *db.AppDB
	Metrics          *metrics.Metrics
	MetricsAllowlist *middlewares.MetricsAllowlist
}

func CreateRouter(database *db.AppDB) *TypeRouter {
	return &TypeRouter{
		RouterMux: http.NewServeMux(),
		DB:        database,
	}
}

func (api *TypeRouter) RegisterRouter() {
	peerService := services.NewPeerService(api.DB.Peers)
	usersController := &controllers.UsersController{
		Repo:         api.DB.Users,
		PeersRepo:    api.DB.Peers,
		DB:           api.DB.SQL,
		LoginLimiter: services.NewLoginLimiter(),
	}
	peersController := &controllers.PeersController{Service: peerService, LiveStats: peerService.LivePeerStats}
	settingsController := &controllers.SettingsController{Repo: api.DB.Settings}
	streamTokens := middlewares.NewStreamTokenStore()

	if api.Metrics == nil {
		api.Metrics = metrics.New(stats.Collector{Peers: api.DB.Peers, Live: peerService}, api.DB.EndpointIPs)
	}
	metricsHandler := api.Metrics.Handler()
	instrument := api.Metrics.Wrap

	allowlist := middlewares.NewMetricsAllowlist(nil)
	rawAllowed := ""
	if view, err := services.EffectiveSetting(api.DB.Settings, services.SettingMetricsAllowedIPs); err != nil {
		log.Printf("settings unavailable; using METRICS_ALLOWED_IPS fallback: %v", err)
		rawAllowed = os.Getenv("METRICS_ALLOWED_IPS")
	} else {
		rawAllowed = view.Value
	}
	allowlist.Set(middlewares.ParseMetricsAllowedIPs(rawAllowed))
	api.MetricsAllowlist = allowlist
	settingsController.Allowlist = allowlist

	metricsRoute := middlewares.RequireAdminIP(metricsHandler.ServeHTTP)
	rawMetricsToken := os.Getenv("METRICS_TOKEN")
	if token := middlewares.MetricsToken(rawMetricsToken); token != "" {
		metricsRoute = middlewares.MetricsAuthWithDynamicAllowlist(token, allowlist, metricsHandler.ServeHTTP)
	} else if rawMetricsToken != "" {
		log.Printf("METRICS_TOKEN is shorter than %d characters; /metrics stays admin-IP only", middlewares.MetricsTokenMinLength)
	}
	api.RouterMux.HandleFunc("GET /metrics", metricsRoute)
	api.RouterMux.HandleFunc("GET /api/healthCheck", instrument("/api/healthCheck", controllers.HealthCheck))
	api.RouterMux.HandleFunc("GET /api/peers/{publicKey}/config", instrument("/api/peers/{publicKey}/config", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", peersController.GetPeerConfig)))))
	api.RouterMux.HandleFunc("POST /api/createPeer", instrument("/api/createPeer", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", peersController.CreatePeer)))))
	api.RouterMux.HandleFunc("POST /api/streamToken", instrument("/api/streamToken", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.IssueStreamToken(streamTokens)))))
	// streamStats is deliberately not instrumented: the SSE handler needs the
	// original ResponseWriter for http.Flusher and the connection is long-lived.
	api.RouterMux.HandleFunc("GET /api/streamStats", middlewares.RequireAdminIP(middlewares.RequireStreamToken(streamTokens, peersController.StreamLiveStats)))
	api.RouterMux.HandleFunc("DELETE /api/peers/{publicKey}", instrument("/api/peers/{publicKey}", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", peersController.RevokePeer)))))
	api.RouterMux.HandleFunc("GET /api/peers", instrument("/api/peers", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, peersController.GetAllPeers))))
	api.RouterMux.HandleFunc("GET /api/users/{id}/peers", instrument("/api/users/{id}/peers", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, peersController.GetUserPeers))))
	api.RouterMux.HandleFunc("GET /api/users", instrument("/api/users", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", usersController.GetAllUsers)))))
	api.RouterMux.HandleFunc("GET /api/settings", instrument("/api/settings", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", settingsController.GetAll)))))
	api.RouterMux.HandleFunc("PUT /api/settings/{key}", instrument("/api/settings/{key}", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", settingsController.Update)))))
	// Public auth routes (no RequireAuth or RequireAdminIP)
	api.RouterMux.HandleFunc("GET /api/auth/identify", instrument("/api/auth/identify", usersController.Identify))
	api.RouterMux.HandleFunc("POST /api/auth/claim", instrument("/api/auth/claim", usersController.ClaimAccount))

	api.RouterMux.HandleFunc("POST /api/createUser", instrument("/api/createUser", middlewares.RequireAdminIP(middlewares.RequireAuth(api.DB.Users, middlewares.RequireRole("admin", usersController.CreateUser)))))
	api.RouterMux.HandleFunc("POST /api/login", instrument("/api/login", middlewares.RequireAdminIP(usersController.Login)))
	// Logout is not admin-IP restricted: /api/auth/claim issues tokens to peers
	// outside the admin range, and their holders must be able to revoke them.
	api.RouterMux.HandleFunc("POST /api/logout", instrument("/api/logout", middlewares.RequireAuth(api.DB.Users, usersController.Logout)))

	api.RouterMux.HandleFunc("/", api.serveFrontend)
}

// Handler returns the complete HTTP handler: security headers on every
// response, then CORS, then the route mux.
func (api *TypeRouter) Handler() http.Handler {
	return middlewares.SecurityHeaders(middlewares.CORS(api.RouterMux))
}

func ServeDir() string {
	if d := os.Getenv("SERVE_DIR"); d != "" {
		return d
	}
	return "./dist"
}

func staticPath(urlPath string) string {
	rel := strings.TrimPrefix(filepath.Clean("/"+urlPath), "/")
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.Join(ServeDir(), rel)
}

func (api *TypeRouter) serveFrontend(w http.ResponseWriter, r *http.Request) {
	root := ServeDir()
	localPath := staticPath(r.URL.Path)
	if localPath == "" {
		http.NotFound(w, r)
		return
	}

	info, err := os.Stat(localPath)

	if err == nil && !info.IsDir() {
		http.ServeFile(w, r, localPath)
		return
	}

	htmlPath := localPath + ".html"
	if _, err := os.Stat(htmlPath); err == nil {
		http.ServeFile(w, r, htmlPath)
		return
	}

	if err == nil && info.IsDir() {
		indexPath := filepath.Join(localPath, "index.html")
		if _, err := os.Stat(indexPath); err == nil {
			http.ServeFile(w, r, indexPath)
			return
		}
	}

	cleanPath := filepath.Clean(r.URL.Path)
	if strings.Contains(cleanPath, ".") {
		http.NotFound(w, r)
		return
	}

	http.ServeFile(w, r, filepath.Join(root, "index.html"))
}
