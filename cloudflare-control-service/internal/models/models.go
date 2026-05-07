package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ─── Base ────────────────────────────────────────────────────────────────────

type Base struct {
	ID        uuid.UUID      `gorm:"type:uuid;primarykey" json:"id"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

func (b *Base) BeforeCreate(tx *gorm.DB) error {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	return nil
}

// ─── DNS ─────────────────────────────────────────────────────────────────────

type DNSRecord struct {
	Base
	ZoneID     string  `gorm:"index;not null" json:"zone_id"`
	ZoneName   string  `json:"zone_name"`
	CFRecordID string  `gorm:"uniqueIndex" json:"cf_record_id"`
	Type       string  `gorm:"not null" json:"type"` // A, AAAA, CNAME, MX, TXT, SRV, etc.
	Name       string  `gorm:"not null" json:"name"`
	Content    string  `gorm:"not null" json:"content"`
	TTL        int     `json:"ttl"`
	Proxied    bool    `json:"proxied"`
	Priority   *uint16 `json:"priority,omitempty"` // MX / SRV
	Comment    string  `json:"comment,omitempty"`
}

// ─── SSL / Certificate ───────────────────────────────────────────────────────

type SSLCertificate struct {
	Base
	ZoneID          string    `gorm:"index;not null" json:"zone_id"`
	CFCertID        string    `gorm:"uniqueIndex" json:"cf_cert_id"`
	Hosts           []string  `gorm:"type:text[];serializer:json" json:"hosts"`
	Issuer          string    `json:"issuer"`
	Signature       string    `json:"signature"`
	Status          string    `json:"status"`
	BundleMethod    string    `json:"bundle_method"`
	GeoRestrictions string    `json:"geo_restrictions,omitempty"`
	ExpiresOn       time.Time `json:"expires_on"`
	UploadedOn      time.Time `json:"uploaded_on"`
	ModifiedOn      time.Time `json:"modified_on"`
}

// ─── Cache ───────────────────────────────────────────────────────────────────

type CacheRule struct {
	Base
	ZoneID      string `gorm:"index;not null" json:"zone_id"`
	CFRuleID    string `gorm:"uniqueIndex" json:"cf_rule_id"`
	Name        string `gorm:"not null" json:"name"`
	Description string `json:"description"`
	Expression  string `gorm:"type:text;not null" json:"expression"`
	Action      string `gorm:"not null" json:"action"` // cache, bypass, set_cache_settings
	TTL         *int   `json:"ttl,omitempty"`
	Enabled     bool   `gorm:"default:true" json:"enabled"`
	Priority    int    `json:"priority"`
}

type PurgeRequest struct {
	Base
	ZoneID      string     `gorm:"index;not null" json:"zone_id"`
	PurgeType   string     `json:"purge_type"` // everything, files, tags, hosts, prefixes
	Targets     []string   `gorm:"type:text[];serializer:json" json:"targets"`
	Status      string     `json:"status"` // pending, success, failed
	RequestedBy string     `json:"requested_by"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// ─── WAF ─────────────────────────────────────────────────────────────────────

type WAFRule struct {
	Base
	ZoneID       string                 `gorm:"index;not null" json:"zone_id"`
	CFRuleID     string                 `gorm:"uniqueIndex" json:"cf_rule_id"`
	Name         string                 `gorm:"not null" json:"name"`
	Description  string                 `json:"description"`
	Expression   string                 `gorm:"type:text;not null" json:"expression"`
	Action       string                 `gorm:"not null" json:"action"` // block, challenge, js_challenge, log, allow, managed_challenge
	ActionParams map[string]interface{} `gorm:"type:jsonb;serializer:json" json:"action_params,omitempty"`
	Enabled      bool                   `gorm:"default:true" json:"enabled"`
	Priority     int                    `json:"priority"`
	Ref          string                 `json:"ref,omitempty"`
}

// ─── Rate Limit ──────────────────────────────────────────────────────────────

type RateLimitRule struct {
	Base
	ZoneID            string `gorm:"index;not null" json:"zone_id"`
	CFRuleID          string `gorm:"uniqueIndex" json:"cf_rule_id"`
	Name              string `gorm:"not null" json:"name"`
	Description       string `json:"description"`
	Expression        string `gorm:"type:text;not null" json:"expression"`
	Threshold         int    `gorm:"not null" json:"threshold"`
	Period            int    `gorm:"not null" json:"period"` // seconds
	Action            string `gorm:"not null" json:"action"` // block, challenge, log
	MitigationTimeout int    `json:"mitigation_timeout"`
	Enabled           bool   `gorm:"default:true" json:"enabled"`
}

// ─── Workers ─────────────────────────────────────────────────────────────────

type Worker struct {
	Base
	AccountID   string          `gorm:"index;not null" json:"account_id"`
	ScriptName  string          `gorm:"uniqueIndex" json:"script_name"`
	Etag        string          `json:"etag"`
	Size        int             `json:"size"`
	Routes      []WorkerRoute   `gorm:"foreignKey:WorkerID" json:"routes,omitempty"`
	ModifiedOn  time.Time       `json:"modified_on"`
	DeployedBy  string          `json:"deployed_by"`
	ContentType string          `json:"content_type"` // application/javascript, esm
	CompatDate  string          `json:"compat_date,omitempty"`
	Bindings    []WorkerBinding `gorm:"foreignKey:WorkerID;serializer:json" json:"bindings,omitempty"`
}

type WorkerRoute struct {
	Base
	WorkerID   uuid.UUID `gorm:"type:uuid;index" json:"worker_id"`
	ZoneID     string    `gorm:"index" json:"zone_id"`
	CFRouteID  string    `gorm:"uniqueIndex" json:"cf_route_id"`
	Pattern    string    `gorm:"not null" json:"pattern"`
	ScriptName string    `json:"script_name"`
	Enabled    bool      `gorm:"default:true" json:"enabled"`
}

type WorkerBinding struct {
	Base
	WorkerID uuid.UUID `gorm:"type:uuid;index" json:"worker_id"`
	Name     string    `json:"name"`
	Type     string    `json:"type"` // kv_namespace, r2_bucket, d1_database, secret_text, etc.
	Value    string    `json:"value"`
}

// ─── Pages ───────────────────────────────────────────────────────────────────

type PagesProject struct {
	Base
	AccountID         string                 `gorm:"index;not null" json:"account_id"`
	Name              string                 `gorm:"uniqueIndex" json:"name"`
	Subdomain         string                 `json:"subdomain"`
	Domains           []string               `gorm:"type:text[];serializer:json" json:"domains"`
	Source            PagesSource            `gorm:"type:jsonb;serializer:json" json:"source"`
	BuildConfig       PagesBuildConfig       `gorm:"type:jsonb;serializer:json" json:"build_config"`
	DeploymentConfigs PagesDeploymentConfigs `gorm:"type:jsonb;serializer:json" json:"deployment_configs"`
	LatestDeployment  *PagesDeployment       `gorm:"-" json:"latest_deployment,omitempty"`
}

type PagesSource struct {
	Type   string                 `json:"type"` // github, gitlab
	Config map[string]interface{} `json:"config"`
}

type PagesBuildConfig struct {
	BuildCommand   string `json:"build_command"`
	DestinationDir string `json:"destination_dir"`
	RootDir        string `json:"root_dir"`
	WebAnalytics   bool   `json:"web_analytics"`
}

type PagesDeploymentConfigs struct {
	Production map[string]interface{} `json:"production"`
	Preview    map[string]interface{} `json:"preview"`
}

type PagesDeployment struct {
	Base
	ProjectID     uuid.UUID `gorm:"type:uuid;index" json:"project_id"`
	CFDeployID    string    `gorm:"uniqueIndex" json:"cf_deploy_id"`
	Environment   string    `json:"environment"` // production, preview
	URL           string    `json:"url"`
	Status        string    `json:"status"` // success, failure, canceled, in_progress
	Trigger       string    `json:"trigger"`
	CommitHash    string    `json:"commit_hash,omitempty"`
	CommitMsg     string    `json:"commit_msg,omitempty"`
	Branch        string    `json:"branch,omitempty"`
	DeployedBy    string    `json:"deployed_by"`
	BuildDuration int       `json:"build_duration_ms"`
}

// ─── R2 ──────────────────────────────────────────────────────────────────────

type R2Bucket struct {
	Base
	AccountID      string            `gorm:"index;not null" json:"account_id"`
	Name           string            `gorm:"uniqueIndex" json:"name"`
	Location       string            `json:"location"` // apac, eeur, enam, wnam, weur
	StorageClass   string            `json:"storage_class"`
	CreationDate   time.Time         `json:"creation_date"`
	ObjectCount    int64             `json:"object_count"`
	BytesUsed      int64             `json:"bytes_used"`
	CORSRules      []R2CORSRule      `gorm:"type:jsonb;serializer:json" json:"cors_rules,omitempty"`
	LifecycleRules []R2LifecycleRule `gorm:"type:jsonb;serializer:json" json:"lifecycle_rules,omitempty"`
}

type R2CORSRule struct {
	AllowedOrigins []string `json:"allowed_origins"`
	AllowedMethods []string `json:"allowed_methods"`
	AllowedHeaders []string `json:"allowed_headers,omitempty"`
	MaxAgeSeconds  int      `json:"max_age_seconds,omitempty"`
}

type R2LifecycleRule struct {
	ID              string `json:"id"`
	Enabled         bool   `json:"enabled"`
	AbortIncomplete *int   `json:"abort_incomplete_multipart_days,omitempty"`
	ExpireDays      *int   `json:"expire_days,omitempty"`
}

// ─── Tunnel ──────────────────────────────────────────────────────────────────

type Tunnel struct {
	Base
	AccountID    string             `gorm:"index;not null" json:"account_id"`
	CFTunnelID   string             `gorm:"uniqueIndex" json:"cf_tunnel_id"`
	Name         string             `gorm:"not null" json:"name"`
	Status       string             `json:"status"`      // active, inactive, degraded, down
	TunnelType   string             `json:"tunnel_type"` // cfd_tunnel, warp_connector
	RemoteConfig bool               `json:"remote_config"`
	Connections  []TunnelConnection `gorm:"type:jsonb;serializer:json" json:"connections,omitempty"`
	Ingress      []TunnelIngress    `gorm:"type:jsonb;serializer:json" json:"ingress,omitempty"`
	CreatedAt    time.Time          `json:"created_at"`
}

type TunnelConnection struct {
	ID            string    `json:"id"`
	OriginIP      string    `json:"origin_ip"`
	ConnectedAt   time.Time `json:"connected_at"`
	TunnelID      string    `json:"tunnel_id"`
	ClientID      string    `json:"client_id"`
	ClientVersion string    `json:"client_version"`
}

type TunnelIngress struct {
	Hostname string `json:"hostname"`
	Service  string `json:"service"`
	Path     string `json:"path,omitempty"`
}

// ─── Access / Zero Trust ─────────────────────────────────────────────────────

type AccessApplication struct {
	Base
	AccountID               string         `gorm:"index;not null" json:"account_id"`
	CFAppID                 string         `gorm:"uniqueIndex" json:"cf_app_id"`
	Name                    string         `gorm:"not null" json:"name"`
	Domain                  string         `gorm:"not null" json:"domain"`
	Type                    string         `json:"type"` // self_hosted, saas, ssh, vnc, app_launcher, warp, biso
	SessionDuration         string         `json:"session_duration"`
	Policies                []AccessPolicy `gorm:"type:jsonb;serializer:json" json:"policies,omitempty"`
	AllowedIdps             []string       `gorm:"type:text[];serializer:json" json:"allowed_idps,omitempty"`
	AutoRedirectToIdentity  bool           `json:"auto_redirect_to_identity"`
	EnableBindingCookie     bool           `json:"enable_binding_cookie"`
	HTTPOnlyCookieAttribute bool           `json:"http_only_cookie_attribute"`
	SameSiteCookieAttribute string         `json:"same_site_cookie_attribute"`
}

type AccessPolicy struct {
	Base
	AppID      uuid.UUID                `gorm:"type:uuid;index" json:"app_id"`
	CFPolicyID string                   `gorm:"uniqueIndex" json:"cf_policy_id"`
	Name       string                   `gorm:"not null" json:"name"`
	Precedence int                      `json:"precedence"`
	Decision   string                   `gorm:"not null" json:"decision"` // allow, deny, non_identity, bypass
	Include    []map[string]interface{} `gorm:"type:jsonb;serializer:json" json:"include,omitempty"`
	Exclude    []map[string]interface{} `gorm:"type:jsonb;serializer:json" json:"exclude,omitempty"`
	Require    []map[string]interface{} `gorm:"type:jsonb;serializer:json" json:"require,omitempty"`
}

// ─── Audit Log ───────────────────────────────────────────────────────────────

type AuditLog struct {
	Base
	Service    string                 `gorm:"index;not null" json:"service"`
	Action     string                 `gorm:"index;not null" json:"action"`
	Resource   string                 `gorm:"index" json:"resource"`
	ResourceID string                 `gorm:"index" json:"resource_id"`
	ActorType  string                 `json:"actor_type"` // user, service, api_key, ci
	ActorID    string                 `gorm:"index" json:"actor_id"`
	ActorName  string                 `json:"actor_name"`
	ZoneID     string                 `gorm:"index" json:"zone_id,omitempty"`
	AccountID  string                 `gorm:"index" json:"account_id,omitempty"`
	IPAddress  string                 `json:"ip_address,omitempty"`
	UserAgent  string                 `json:"user_agent,omitempty"`
	RequestID  string                 `gorm:"index" json:"request_id"`
	Before     map[string]interface{} `gorm:"type:jsonb;serializer:json" json:"before,omitempty"`
	After      map[string]interface{} `gorm:"type:jsonb;serializer:json" json:"after,omitempty"`
	Status     string                 `json:"status"` // success, failed
	Error      string                 `json:"error,omitempty"`
	Duration   int64                  `json:"duration_ms"`
}
