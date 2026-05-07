package service

import (
	"bytes"
	"context"
	"fmt"
	"time"

	cf "github.com/cloudflare/cloudflare-go"
	"github.com/rs/zerolog/log"

	cfc "github.com/org/cloudflare-control-service/integration/cloudflare"
	"github.com/org/cloudflare-control-service/internal/models"
)

// ─── Workers Service ──────────────────────────────────────────────────────────

type WorkersService struct {
	client *cfc.Client
	audit  *AuditService
}

func NewWorkersService(client *cfc.Client, audit *AuditService) *WorkersService {
	return &WorkersService{client: client, audit: audit}
}

// ListScripts lists all Worker scripts
func (s *WorkersService) ListScripts(ctx context.Context) ([]models.Worker, error) {
	scripts, err := s.client.API().ListWorkers(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.ListWorkersParams{})
	if err != nil {
		return nil, fmt.Errorf("list workers: %w", err)
	}

	workers := make([]models.Worker, 0, len(scripts.WorkerList))
	for _, sc := range scripts.WorkerList {
		w := models.Worker{
			AccountID:  s.client.AccountID(),
			ScriptName: sc.ID,
			ModifiedOn: sc.ModifiedOn,
		}
		if sc.Etag != "" {
			w.Etag = sc.Etag
		}
		workers = append(workers, w)
	}
	return workers, nil
}

// DeployScript uploads or updates a Worker script
func (s *WorkersService) DeployScript(ctx context.Context, params *WorkerDeployParams, actor Actor) (*models.Worker, error) {
	script, err := s.client.API().UploadWorker(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.CreateWorkerParams{
		ScriptName:        params.ScriptName,
		Script:            params.Script,
		Module:            params.IsModule,
		Bindings:          mapWorkerBindings(params.Bindings),
		CompatibilityDate: params.CompatDate,
	})
	if err != nil {
		return nil, fmt.Errorf("deploy worker: %w", err)
	}

	result := &models.Worker{
		AccountID:  s.client.AccountID(),
		ScriptName: params.ScriptName,
		Etag:       script.Etag,
		Size:       len(params.Script),
		DeployedBy: actor.Name,
		CompatDate: params.CompatDate,
		ModifiedOn: time.Now(),
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "workers",
		Action:     "deploy",
		Resource:   "worker_script",
		ResourceID: params.ScriptName,
		Actor:      actor,
		After:      map[string]interface{}{"script_name": params.ScriptName, "size": result.Size},
		Status:     "success",
	})

	log.Info().Str("script", params.ScriptName).Int("size", result.Size).Msg("Worker deployed")
	return result, nil
}

// DeleteScript deletes a Worker script
func (s *WorkersService) DeleteScript(ctx context.Context, scriptName string, actor Actor) error {
	err := s.client.API().DeleteWorker(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.DeleteWorkerParams{
		ScriptName: scriptName,
	})
	if err != nil {
		return fmt.Errorf("delete worker: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "workers",
		Action:     "delete",
		Resource:   "worker_script",
		ResourceID: scriptName,
		Actor:      actor,
		Status:     "success",
	})

	return nil
}

// ListRoutes lists Worker routes for a zone
func (s *WorkersService) ListRoutes(ctx context.Context, zoneID string) ([]models.WorkerRoute, error) {
	routes, err := s.client.API().ListWorkerRoutes(ctx, cf.ZoneIdentifier(zoneID), cf.ListWorkerRoutesParams{})
	if err != nil {
		return nil, fmt.Errorf("list worker routes: %w", err)
	}

	result := make([]models.WorkerRoute, 0, len(routes.Routes))
	for _, r := range routes.Routes {
		result = append(result, models.WorkerRoute{
			ZoneID:     zoneID,
			CFRouteID:  r.ID,
			Pattern:    r.Pattern,
			ScriptName: r.Script,
			Enabled:    true,
		})
	}
	return result, nil
}

// CreateRoute creates a Worker route
func (s *WorkersService) CreateRoute(ctx context.Context, zoneID string, params *WorkerRouteParams, actor Actor) (*models.WorkerRoute, error) {
	route, err := s.client.API().CreateWorkerRoute(ctx, cf.ZoneIdentifier(zoneID), cf.CreateWorkerRouteParams{
		Pattern: params.Pattern,
		Script:  params.ScriptName,
	})
	if err != nil {
		return nil, fmt.Errorf("create worker route: %w", err)
	}

	result := &models.WorkerRoute{
		ZoneID:     zoneID,
		CFRouteID:  route.ID,
		Pattern:    route.Pattern,
		ScriptName: route.Script,
		Enabled:    true,
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "workers",
		Action:     "create_route",
		Resource:   "worker_route",
		ResourceID: route.ID,
		Actor:      actor,
		ZoneID:     zoneID,
		After:      result,
		Status:     "success",
	})

	return result, nil
}

// DeleteRoute deletes a Worker route
func (s *WorkersService) DeleteRoute(ctx context.Context, zoneID, routeID string, actor Actor) error {
	err := s.client.API().DeleteWorkerRoute(ctx, cf.ZoneIdentifier(zoneID), routeID)
	if err != nil {
		return fmt.Errorf("delete worker route: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "workers",
		Action:     "delete_route",
		Resource:   "worker_route",
		ResourceID: routeID,
		Actor:      actor,
		ZoneID:     zoneID,
		Status:     "success",
	})

	return nil
}

func mapWorkerBindings(bindings []WorkerBindingParam) []cf.WorkerBinding {
	var result []cf.WorkerBinding
	for _, b := range bindings {
		switch b.Type {
		case "kv_namespace":
			result = append(result, cf.WorkerKvNamespaceBinding{Namespace: b.Value})
		case "r2_bucket":
			result = append(result, cf.WorkerR2BucketBinding{BucketName: b.Value})
		case "secret_text":
			result = append(result, cf.WorkerSecretTextBinding{Text: b.Value})
		case "plain_text":
			result = append(result, cf.WorkerPlainTextBinding{Text: b.Value})
		}
	}
	return result
}

// ─── Pages Service ────────────────────────────────────────────────────────────

type PagesService struct {
	client *cfc.Client
	audit  *AuditService
}

func NewPagesService(client *cfc.Client, audit *AuditService) *PagesService {
	return &PagesService{client: client, audit: audit}
}

// ListProjects lists all Pages projects
func (s *PagesService) ListProjects(ctx context.Context) ([]models.PagesProject, error) {
	projects, err := s.client.API().ListPagesProjects(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.ListPagesProjectsParams{})
	if err != nil {
		return nil, fmt.Errorf("list pages projects: %w", err)
	}

	result := make([]models.PagesProject, 0, len(projects))
	for _, p := range projects {
		result = append(result, mapCFPagesProject(p))
	}
	return result, nil
}

// GetProject returns a Pages project
func (s *PagesService) GetProject(ctx context.Context, projectName string) (*models.PagesProject, error) {
	p, err := s.client.API().GetPagesProject(ctx, cf.AccountIdentifier(s.client.AccountID()), projectName)
	if err != nil {
		return nil, fmt.Errorf("get pages project: %w", err)
	}
	result := mapCFPagesProject(p)
	return &result, nil
}

// ListDeployments lists deployments for a project
func (s *PagesService) ListDeployments(ctx context.Context, projectName string) ([]models.PagesDeployment, error) {
	deps, _, err := s.client.API().ListPagesDeployments(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.ListPagesDeploymentsParams{
		ProjectName: projectName,
	})
	if err != nil {
		return nil, fmt.Errorf("list pages deployments: %w", err)
	}

	result := make([]models.PagesDeployment, 0, len(deps))
	for _, d := range deps {
		result = append(result, mapCFPagesDeployment(d))
	}
	return result, nil
}

// TriggerDeployment triggers a new deployment
func (s *PagesService) TriggerDeployment(ctx context.Context, projectName string, actor Actor) (*models.PagesDeployment, error) {
	dep, err := s.client.API().CreatePagesDeployment(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.CreatePagesDeploymentParams{
		ProjectName: projectName,
	})
	if err != nil {
		return nil, fmt.Errorf("trigger pages deployment: %w", err)
	}

	result := mapCFPagesDeployment(dep)

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "pages",
		Action:     "deploy",
		Resource:   "pages_project",
		ResourceID: projectName,
		Actor:      actor,
		After:      map[string]interface{}{"deployment_id": dep.ID, "environment": dep.Environment},
		Status:     "success",
	})

	log.Info().Str("project", projectName).Str("deploy_id", dep.ID).Msg("Pages deployment triggered")
	return &result, nil
}

// RollbackDeployment rolls back to a specific deployment
func (s *PagesService) RollbackDeployment(ctx context.Context, projectName, deploymentID string, actor Actor) error {
	err := s.client.API().RollbackPagesDeployment(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.RollbackPagesDeploymentParams{
		ProjectName:  projectName,
		DeploymentID: deploymentID,
	})
	if err != nil {
		return fmt.Errorf("rollback pages deployment: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "pages",
		Action:     "rollback",
		Resource:   "pages_deployment",
		ResourceID: deploymentID,
		Actor:      actor,
		Status:     "success",
	})

	return nil
}

func mapCFPagesProject(p cf.PagesProject) models.PagesProject {
	return models.PagesProject{
		AccountID: p.AccountID,
		Name:      p.Name,
		Subdomain: p.SubDomain,
	}
}

func mapCFPagesDeployment(d cf.PagesProjectDeployment) models.PagesDeployment {
	return models.PagesDeployment{
		CFDeployID:  d.ID,
		Environment: d.Environment,
		URL:         d.URL,
		Status:      string(d.LatestStage.Status),
	}
}

// ─── R2 Service ───────────────────────────────────────────────────────────────

type R2Service struct {
	client *cfc.Client
	audit  *AuditService
}

func NewR2Service(client *cfc.Client, audit *AuditService) *R2Service {
	return &R2Service{client: client, audit: audit}
}

// ListBuckets lists all R2 buckets
func (s *R2Service) ListBuckets(ctx context.Context) ([]models.R2Bucket, error) {
	buckets, err := s.client.API().ListR2Buckets(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.ListR2BucketsParams{})
	if err != nil {
		return nil, fmt.Errorf("list r2 buckets: %w", err)
	}

	result := make([]models.R2Bucket, 0, len(buckets.Buckets))
	for _, b := range buckets.Buckets {
		result = append(result, models.R2Bucket{
			AccountID:    s.client.AccountID(),
			Name:         b.Name,
			Location:     b.Location,
			StorageClass: b.StorageClass,
			CreationDate: b.CreationDate,
		})
	}
	return result, nil
}

// CreateBucket creates an R2 bucket
func (s *R2Service) CreateBucket(ctx context.Context, params *R2BucketParams, actor Actor) (*models.R2Bucket, error) {
	err := s.client.API().CreateR2Bucket(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.CreateR2BucketParameters{
		Name:         params.Name,
		LocationHint: params.Location,
		StorageClass: params.StorageClass,
	})
	if err != nil {
		return nil, fmt.Errorf("create r2 bucket: %w", err)
	}

	result := &models.R2Bucket{
		AccountID:    s.client.AccountID(),
		Name:         params.Name,
		Location:     params.Location,
		StorageClass: params.StorageClass,
		CreationDate: time.Now(),
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "r2",
		Action:     "create",
		Resource:   "r2_bucket",
		ResourceID: params.Name,
		Actor:      actor,
		After:      result,
		Status:     "success",
	})

	log.Info().Str("bucket", params.Name).Str("location", params.Location).Msg("R2 bucket created")
	return result, nil
}

// DeleteBucket deletes an R2 bucket
func (s *R2Service) DeleteBucket(ctx context.Context, bucketName string, actor Actor) error {
	err := s.client.API().DeleteR2Bucket(ctx, cf.AccountIdentifier(s.client.AccountID()), bucketName)
	if err != nil {
		return fmt.Errorf("delete r2 bucket: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "r2",
		Action:     "delete",
		Resource:   "r2_bucket",
		ResourceID: bucketName,
		Actor:      actor,
		Status:     "success",
	})

	return nil
}

// GetBucketUsage returns bucket usage statistics
func (s *R2Service) GetBucketUsage(ctx context.Context, bucketName string) (*R2Usage, error) {
	// Note: R2 usage via Analytics API
	return &R2Usage{
		BucketName: bucketName,
		Note:       "Detailed usage available via Cloudflare Analytics API",
	}, nil
}

// ─── Tunnel Service ───────────────────────────────────────────────────────────

type TunnelService struct {
	client *cfc.Client
	audit  *AuditService
}

func NewTunnelService(client *cfc.Client, audit *AuditService) *TunnelService {
	return &TunnelService{client: client, audit: audit}
}

// ListTunnels lists all Cloudflare Tunnels
func (s *TunnelService) ListTunnels(ctx context.Context) ([]models.Tunnel, error) {
	tunnels, _, err := s.client.API().ListTunnels(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.TunnelListParams{})
	if err != nil {
		return nil, fmt.Errorf("list tunnels: %w", err)
	}

	result := make([]models.Tunnel, 0, len(tunnels))
	for _, t := range tunnels {
		result = append(result, models.Tunnel{
			AccountID:  s.client.AccountID(),
			CFTunnelID: t.ID,
			Name:       t.Name,
			Status:     t.Status,
			TunnelType: t.TunnelType,
		})
	}
	return result, nil
}

// CreateTunnel creates a new Cloudflare Tunnel
func (s *TunnelService) CreateTunnel(ctx context.Context, params *TunnelParams, actor Actor) (*models.Tunnel, error) {
	tunnel, err := s.client.API().CreateTunnel(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.TunnelCreateParams{
		Name:      params.Name,
		Secret:    params.Secret,
		ConfigSrc: "cloudflare",
	})
	if err != nil {
		return nil, fmt.Errorf("create tunnel: %w", err)
	}

	result := &models.Tunnel{
		AccountID:    s.client.AccountID(),
		CFTunnelID:   tunnel.ID,
		Name:         tunnel.Name,
		Status:       tunnel.Status,
		TunnelType:   tunnel.TunnelType,
		RemoteConfig: true,
		CreatedAt:    time.Now(),
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "tunnel",
		Action:     "create",
		Resource:   "tunnel",
		ResourceID: tunnel.ID,
		Actor:      actor,
		After:      map[string]interface{}{"name": tunnel.Name, "id": tunnel.ID},
		Status:     "success",
	})

	log.Info().Str("tunnel", tunnel.Name).Str("id", tunnel.ID).Msg("Tunnel created")
	return result, nil
}

// GetTunnelToken returns a tunnel token for cloudflared
func (s *TunnelService) GetTunnelToken(ctx context.Context, tunnelID string) (string, error) {
	token, err := s.client.API().GetTunnelToken(ctx, cf.AccountIdentifier(s.client.AccountID()), tunnelID)
	if err != nil {
		return "", fmt.Errorf("get tunnel token: %w", err)
	}
	return token, nil
}

// DeleteTunnel deletes a tunnel
func (s *TunnelService) DeleteTunnel(ctx context.Context, tunnelID string, actor Actor) error {
	err := s.client.API().DeleteTunnel(ctx, cf.AccountIdentifier(s.client.AccountID()), tunnelID)
	if err != nil {
		return fmt.Errorf("delete tunnel: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "tunnel",
		Action:     "delete",
		Resource:   "tunnel",
		ResourceID: tunnelID,
		Actor:      actor,
		Status:     "success",
	})

	return nil
}

// ConfigureIngress configures tunnel ingress rules
func (s *TunnelService) ConfigureIngress(ctx context.Context, tunnelID string, ingress []models.TunnelIngress, actor Actor) error {
	rules := make([]cf.UnvalidatedIngressRule, 0, len(ingress))
	for _, ing := range ingress {
		rules = append(rules, cf.UnvalidatedIngressRule{
			Hostname: ing.Hostname,
			Service:  ing.Service,
			Path:     ing.Path,
		})
	}
	// Add catch-all
	rules = append(rules, cf.UnvalidatedIngressRule{Service: "http_status:404"})

	_, err := s.client.API().UpdateTunnelConfiguration(ctx, cf.AccountIdentifier(s.client.AccountID()), cf.TunnelConfigurationParams{
		TunnelID: tunnelID,
		Config: cf.TunnelConfiguration{
			Ingress: rules,
		},
	})
	if err != nil {
		return fmt.Errorf("configure tunnel ingress: %w", err)
	}

	go s.audit.Log(context.Background(), AuditEntry{
		Service:    "tunnel",
		Action:     "configure_ingress",
		Resource:   "tunnel",
		ResourceID: tunnelID,
		Actor:      actor,
		After:      map[string]interface{}{"ingress_count": len(ingress)},
		Status:     "success",
	})

	return nil
}

// ─── Shared DTOs ─────────────────────────────────────────────────────────────

type WorkerDeployParams struct {
	ScriptName string               `json:"script_name" binding:"required"`
	Script     string               `json:"script" binding:"required"`
	IsModule   bool                 `json:"is_module"`
	CompatDate string               `json:"compat_date"`
	Bindings   []WorkerBindingParam `json:"bindings,omitempty"`
}

type WorkerBindingParam struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

type WorkerRouteParams struct {
	Pattern    string `json:"pattern" binding:"required"`
	ScriptName string `json:"script_name" binding:"required"`
}

type R2BucketParams struct {
	Name         string `json:"name" binding:"required"`
	Location     string `json:"location"`      // apac, eeur, enam, wnam, weur
	StorageClass string `json:"storage_class"` // Standard, InfrequentAccess
}

type R2Usage struct {
	BucketName  string    `json:"bucket_name"`
	ObjectCount int64     `json:"object_count"`
	BytesUsed   int64     `json:"bytes_used"`
	UpdatedAt   time.Time `json:"updated_at"`
	Note        string    `json:"note,omitempty"`
}

type TunnelParams struct {
	Name   string `json:"name" binding:"required"`
	Secret string `json:"secret,omitempty"`
}

// ensure bytes import is used
var _ = bytes.NewBufferString
