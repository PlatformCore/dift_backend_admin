package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/org/cloudflare-control-service/config"
	"github.com/org/cloudflare-control-service/internal/adapter/inbound/http/middleware"
)

// Services groups all service handlers
type Services struct {
	DNS       *DNSHandler
	Cache     *CacheHandler
	WAF       *WAFHandler
	RateLimit *RateLimitHandler
	Workers   *WorkersHandler
	Pages     *PagesHandler
	R2        *R2Handler
	Tunnel    *TunnelHandler
	Audit     *AuditHandler
}

// NewRouter builds and returns the Gin engine
func NewRouter(cfg *config.Config, rdb *redis.Client, svcs *Services) *gin.Engine {
	if cfg.Server.Mode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()

	// ── Global middleware ───────────────────────────────────────────────────────
	r.Use(middleware.Recovery())
	r.Use(middleware.RequestID())
	r.Use(middleware.Logger())
	r.Use(middleware.CORS([]string{"*"}))
	r.Use(middleware.RateLimit(rdb, cfg.RateLimit.RequestsPerSecond))

	// ── Health / Readiness ─────────────────────────────────────────────────────
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/ready", func(c *gin.Context) {
		// Could check DB / Redis connectivity here
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})

	// ── API v1 ─────────────────────────────────────────────────────────────────
	v1 := r.Group("/api/v1")
	v1.Use(middleware.JWTAuth(&cfg.Auth))
	v1.Use(middleware.RequireZoneAccess())

	// ── Zones (zone-scoped) ────────────────────────────────────────────────────
	zones := v1.Group("/zones/:zoneId")
	{
		// DNS
		dns := zones.Group("/dns")
		{
			dns.GET("", svcs.DNS.List)
			dns.POST("", svcs.DNS.Create)
			dns.POST("/bulk", svcs.DNS.BulkCreate)
			dns.POST("/import", svcs.DNS.Import)
			dns.GET("/:recordId", svcs.DNS.Get)
			dns.PUT("/:recordId", svcs.DNS.Update)
			dns.DELETE("/:recordId", svcs.DNS.Delete)
		}

		// Cache
		cache := zones.Group("/cache")
		{
			cache.POST("/purge/everything", svcs.Cache.PurgeEverything)
			cache.POST("/purge/files", svcs.Cache.PurgeFiles)
			cache.POST("/purge/tags", svcs.Cache.PurgeTags)
			cache.POST("/purge/hosts", svcs.Cache.PurgeHosts)
			cache.POST("/purge/prefixes", svcs.Cache.PurgePrefixes)
			cache.GET("/rules", svcs.Cache.ListRules)
		}

		// WAF
		waf := zones.Group("/waf")
		{
			waf.GET("/rules", svcs.WAF.List)
			waf.POST("/rules", svcs.WAF.Create)
			waf.PUT("/rulesets/:rulesetId/rules/:ruleId", svcs.WAF.Update)
			waf.DELETE("/rulesets/:rulesetId/rules/:ruleId", svcs.WAF.Delete)
			waf.POST("/validate", svcs.WAF.ValidateExpression)
		}

		// Rate Limit
		rl := zones.Group("/rate-limits")
		{
			rl.GET("", svcs.RateLimit.List)
			rl.POST("", svcs.RateLimit.Create)
			rl.DELETE("/rulesets/:rulesetId/rules/:ruleId", svcs.RateLimit.Delete)
		}

		// Worker Routes (zone-scoped)
		zones.GET("/workers/routes", svcs.Workers.ListRoutes)
		zones.POST("/workers/routes", svcs.Workers.CreateRoute)
		zones.DELETE("/workers/routes/:routeId", svcs.Workers.DeleteRoute)
	}

	// ── Account-scoped ─────────────────────────────────────────────────────────
	account := v1.Group("/account")
	{
		// Workers
		workers := account.Group("/workers")
		{
			workers.GET("/scripts", svcs.Workers.ListScripts)
			workers.POST("/scripts", svcs.Workers.Deploy)
			workers.DELETE("/scripts/:scriptName", svcs.Workers.Delete)
		}

		// Pages
		pages := account.Group("/pages")
		{
			pages.GET("/projects", svcs.Pages.ListProjects)
			pages.GET("/projects/:projectName", svcs.Pages.GetProject)
			pages.GET("/projects/:projectName/deployments", svcs.Pages.ListDeployments)
			pages.POST("/projects/:projectName/deployments", svcs.Pages.TriggerDeployment)
			pages.POST("/projects/:projectName/deployments/:deploymentId/rollback", svcs.Pages.Rollback)
		}

		// R2
		r2 := account.Group("/r2")
		{
			r2.GET("/buckets", svcs.R2.ListBuckets)
			r2.POST("/buckets", svcs.R2.CreateBucket)
			r2.DELETE("/buckets/:bucketName", svcs.R2.DeleteBucket)
			r2.GET("/buckets/:bucketName/usage", svcs.R2.GetUsage)
		}

		// Tunnels
		tunnels := account.Group("/tunnels")
		{
			tunnels.GET("", svcs.Tunnel.List)
			tunnels.POST("", svcs.Tunnel.Create)
			tunnels.DELETE("/:tunnelId", svcs.Tunnel.Delete)
			tunnels.GET("/:tunnelId/token", svcs.Tunnel.GetToken)
			tunnels.PUT("/:tunnelId/ingress", svcs.Tunnel.ConfigureIngress)
		}
	}

	// ── Audit Logs ─────────────────────────────────────────────────────────────
	v1.GET("/audit", svcs.Audit.List)

	// ── 404 ───────────────────────────────────────────────────────────────────
	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": "route not found"})
	})

	return r
}
