// ui/src/App.tsx — Analytics Dashboard
import { useState, useEffect, useCallback, useRef } from "react";
import {
  LineChart, Line, BarChart, Bar, PieChart, Pie, Cell,
  XAxis, YAxis, CartesianGrid, Tooltip, Legend, ResponsiveContainer,
  AreaChart, Area, RadarChart, Radar, PolarGrid, PolarAngleAxis, PolarRadiusAxis,
  ScatterChart, Scatter, ZAxis,
} from "recharts";
import {
  AlertTriangle, Activity, TrendingUp, TrendingDown, Minus,
  Shield, Zap, Map, Users, Truck, DollarSign, BarChart2,
  Search, Bell, Settings, Download, RefreshCw, Eye, ChevronRight,
  Server, Database, GitBranch, Clock, Target, Flame, CheckCircle,
  XCircle, AlertCircle, Info, Package, Navigation, Star,
} from "lucide-react";

// ─────────────────────────────────────────────────────────────
//  Design Tokens — colour palette
// ─────────────────────────────────────────────────────────────

const COLORS = {
  // Primary palette
  primary:   "#6366f1", // indigo-500
  secondary: "#8b5cf6", // violet-500
  accent:    "#06b6d4", // cyan-500

  // Semantic
  success:  "#10b981", // emerald-500
  warning:  "#f59e0b", // amber-500
  danger:   "#ef4444", // red-500
  info:     "#3b82f6", // blue-500

  // Chart series (10 distinct)
  series: [
    "#6366f1", "#06b6d4", "#10b981", "#f59e0b", "#ef4444",
    "#8b5cf6", "#ec4899", "#14b8a6", "#f97316", "#84cc16",
  ],

  // Backgrounds
  bg:       "#0f172a", // slate-900
  bgCard:   "#1e293b", // slate-800
  bgHover:  "#334155", // slate-700
  border:   "#334155",

  // Text
  textPrimary:   "#f1f5f9",
  textSecondary: "#94a3b8",
  textMuted:     "#475569",
};

const RISK_COLORS: Record<string, string> = {
  green:  COLORS.success,
  yellow: COLORS.warning,
  orange: "#f97316",
  red:    COLORS.danger,
};

const LEVEL_COLORS: Record<string, string> = {
  critical: COLORS.danger,
  warning:  COLORS.warning,
  info:     COLORS.info,
  low:      COLORS.success,
};

// ─────────────────────────────────────────────────────────────
//  Types
// ─────────────────────────────────────────────────────────────

interface ReportCard {
  id: string;
  title: string;
  category: string;
  generated_at: string;
  summary: Record<string, unknown>;
  charts?: ChartData[];
  tables?: TableData[];
  alerts?: Alert[];
}

interface ChartData {
  type: "bar" | "line" | "pie" | "heatmap";
  title: string;
  labels: string[];
  series: { name: string; values: number[] }[];
}

interface TableData {
  title: string;
  headers: string[];
  rows: string[][];
}

interface Alert {
  level: "critical" | "warning" | "info";
  message: string;
}

interface KPIResult {
  metric_id: string;
  window: string;
  count: number;
  sum: number;
  avg: number;
  delta_pct: number;
  trend_dir: "up" | "down" | "flat";
  rate_per_min: number;
  alert: string;
}

interface ServiceHealth {
  service_name: string;
  health_score: number;
  error_rate_pct: number;
  p99_ms: number;
  availability_pct: number;
  pod_restarts: number;
  oom_kills: number;
  has_active_alert: boolean;
}

// ─────────────────────────────────────────────────────────────
//  API client
// ─────────────────────────────────────────────────────────────

const API_BASE = import.meta.env.VITE_ADMIN_API_URL ?? "http://localhost:8080";
const API_KEY  = import.meta.env.VITE_ADMIN_API_KEY  ?? "dev-key";

async function apiFetch<T>(path: string): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    headers: { "X-Admin-API-Key": API_KEY },
  });
  if (!res.ok) throw new Error(`API ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}

// ─────────────────────────────────────────────────────────────
//  Shared UI primitives
// ─────────────────────────────────────────────────────────────

function Card({ children, className = "" }: { children: React.ReactNode; className?: string }) {
  return (
    <div
      style={{ background: COLORS.bgCard, border: `1px solid ${COLORS.border}` }}
      className={`rounded-xl p-5 ${className}`}
    >
      {children}
    </div>
  );
}

function Badge({ level, text }: { level: string; text: string }) {
  const color = LEVEL_COLORS[level] ?? COLORS.textSecondary;
  return (
    <span
      className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-semibold"
      style={{ background: color + "22", color }}
    >
      {text}
    </span>
  );
}

function KPICard({ label, value, delta, trend, color = COLORS.primary }: {
  label: string; value: string; delta?: string; trend?: string; color?: string;
}) {
  const TrendIcon = trend === "up" ? TrendingUp : trend === "down" ? TrendingDown : Minus;
  return (
    <Card>
      <p style={{ color: COLORS.textSecondary }} className="text-xs uppercase tracking-widest mb-1">{label}</p>
      <p style={{ color: COLORS.textPrimary }} className="text-2xl font-bold">{value}</p>
      {delta && (
        <div className="flex items-center gap-1 mt-1">
          <TrendIcon size={12} style={{ color }} />
          <span className="text-xs" style={{ color }}>{delta}</span>
        </div>
      )}
    </Card>
  );
}

function SectionTitle({ icon: Icon, title, sub }: { icon: React.ElementType; title: string; sub?: string }) {
  return (
    <div className="flex items-center gap-3 mb-4">
      <div className="p-2 rounded-lg" style={{ background: COLORS.primary + "22" }}>
        <Icon size={18} style={{ color: COLORS.primary }} />
      </div>
      <div>
        <h2 style={{ color: COLORS.textPrimary }} className="text-lg font-bold">{title}</h2>
        {sub && <p style={{ color: COLORS.textSecondary }} className="text-xs">{sub}</p>}
      </div>
    </div>
  );
}

function AlertBanner({ alerts }: { alerts: Alert[] }) {
  if (!alerts?.length) return null;
  return (
    <div className="space-y-1 mt-3">
      {alerts.map((a, i) => {
        const color = LEVEL_COLORS[a.level] ?? COLORS.info;
        const Icon = a.level === "critical" ? XCircle : a.level === "warning" ? AlertTriangle : Info;
        return (
          <div key={i} className="flex items-start gap-2 rounded-lg p-2 text-xs"
            style={{ background: color + "15", border: `1px solid ${color}40` }}>
            <Icon size={13} style={{ color }} className="mt-0.5 shrink-0" />
            <span style={{ color: COLORS.textPrimary }}>{a.message}</span>
          </div>
        );
      })}
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  Chart wrappers
// ─────────────────────────────────────────────────────────────

function DynBarChart({ data }: { data: ChartData }) {
  const chartData = data.labels.map((label, i) => {
    const pt: Record<string, unknown> = { label };
    data.series.forEach(s => { pt[s.name] = s.values[i] ?? 0; });
    return pt;
  });
  return (
    <div>
      <p style={{ color: COLORS.textSecondary }} className="text-xs mb-2">{data.title}</p>
      <ResponsiveContainer width="100%" height={220}>
        <BarChart data={chartData} margin={{ top: 4, right: 8, bottom: 24, left: 0 }}>
          <CartesianGrid strokeDasharray="3 3" stroke={COLORS.border} />
          <XAxis dataKey="label" tick={{ fill: COLORS.textMuted, fontSize: 10 }} angle={-30} textAnchor="end" interval="preserveStartEnd" />
          <YAxis tick={{ fill: COLORS.textMuted, fontSize: 10 }} />
          <Tooltip contentStyle={{ background: COLORS.bgCard, border: `1px solid ${COLORS.border}`, borderRadius: 8 }} labelStyle={{ color: COLORS.textPrimary }} />
          <Legend wrapperStyle={{ color: COLORS.textSecondary, fontSize: 11 }} />
          {data.series.map((s, i) => (
            <Bar key={s.name} dataKey={s.name} fill={COLORS.series[i % COLORS.series.length]} radius={[3, 3, 0, 0]} />
          ))}
        </BarChart>
      </ResponsiveContainer>
    </div>
  );
}

function DynLineChart({ data }: { data: ChartData }) {
  const chartData = data.labels.map((label, i) => {
    const pt: Record<string, unknown> = { label };
    data.series.forEach(s => { pt[s.name] = s.values[i] ?? 0; });
    return pt;
  });
  return (
    <div>
      <p style={{ color: COLORS.textSecondary }} className="text-xs mb-2">{data.title}</p>
      <ResponsiveContainer width="100%" height={220}>
        <AreaChart data={chartData} margin={{ top: 4, right: 8, bottom: 24, left: 0 }}>
          <defs>
            {data.series.map((s, i) => (
              <linearGradient key={s.name} id={`grad${i}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="5%" stopColor={COLORS.series[i % COLORS.series.length]} stopOpacity={0.3} />
                <stop offset="95%" stopColor={COLORS.series[i % COLORS.series.length]} stopOpacity={0} />
              </linearGradient>
            ))}
          </defs>
          <CartesianGrid strokeDasharray="3 3" stroke={COLORS.border} />
          <XAxis dataKey="label" tick={{ fill: COLORS.textMuted, fontSize: 10 }} angle={-30} textAnchor="end" interval="preserveStartEnd" />
          <YAxis tick={{ fill: COLORS.textMuted, fontSize: 10 }} />
          <Tooltip contentStyle={{ background: COLORS.bgCard, border: `1px solid ${COLORS.border}`, borderRadius: 8 }} />
          <Legend wrapperStyle={{ color: COLORS.textSecondary, fontSize: 11 }} />
          {data.series.map((s, i) => (
            <Area key={s.name} type="monotone" dataKey={s.name}
              stroke={COLORS.series[i % COLORS.series.length]}
              fill={`url(#grad${i})`}
              strokeWidth={2} dot={false} />
          ))}
        </AreaChart>
      </ResponsiveContainer>
    </div>
  );
}

function DynPieChart({ data }: { data: ChartData }) {
  const chartData = data.labels.map((name, i) => ({
    name, value: data.series[0]?.values[i] ?? 0,
  }));
  return (
    <div>
      <p style={{ color: COLORS.textSecondary }} className="text-xs mb-2">{data.title}</p>
      <ResponsiveContainer width="100%" height={220}>
        <PieChart>
          <Pie data={chartData} cx="50%" cy="50%" innerRadius={55} outerRadius={85}
            paddingAngle={3} dataKey="value" label={({ name, percent }) => `${name} ${(percent * 100).toFixed(0)}%`}
            labelLine={false}>
            {chartData.map((_, i) => (
              <Cell key={i} fill={COLORS.series[i % COLORS.series.length]} />
            ))}
          </Pie>
          <Tooltip contentStyle={{ background: COLORS.bgCard, border: `1px solid ${COLORS.border}`, borderRadius: 8 }} />
        </PieChart>
      </ResponsiveContainer>
    </div>
  );
}

function DynChart({ data }: { data: ChartData }) {
  if (data.type === "pie") return <DynPieChart data={data} />;
  if (data.type === "line") return <DynLineChart data={data} />;
  return <DynBarChart data={data} />;
}

// ─────────────────────────────────────────────────────────────
//  Data Table
// ─────────────────────────────────────────────────────────────

function DataTable({ table }: { table: TableData }) {
  const [filter, setFilter] = useState("");
  const filtered = filter
    ? table.rows.filter(row => row.some(cell => cell.toLowerCase().includes(filter.toLowerCase())))
    : table.rows;

  return (
    <div className="mt-3">
      <div className="flex items-center justify-between mb-2">
        <p style={{ color: COLORS.textSecondary }} className="text-xs font-semibold uppercase tracking-wide">{table.title}</p>
        {table.rows.length > 5 && (
          <div className="flex items-center gap-1 rounded-lg px-2 py-1" style={{ background: COLORS.bg }}>
            <Search size={11} style={{ color: COLORS.textMuted }} />
            <input className="bg-transparent text-xs outline-none w-28"
              style={{ color: COLORS.textPrimary }}
              placeholder="Filter..."
              value={filter}
              onChange={e => setFilter(e.target.value)} />
          </div>
        )}
      </div>
      <div className="overflow-x-auto rounded-lg" style={{ border: `1px solid ${COLORS.border}` }}>
        <table className="w-full text-xs">
          <thead>
            <tr style={{ background: COLORS.bg }}>
              {table.headers.map((h, i) => (
                <th key={i} className="px-3 py-2 text-left font-semibold"
                  style={{ color: COLORS.textSecondary, borderBottom: `1px solid ${COLORS.border}` }}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {filtered.slice(0, 50).map((row, ri) => (
              <tr key={ri} className="transition-colors"
                style={{ borderBottom: `1px solid ${COLORS.border}20` }}
                onMouseEnter={e => (e.currentTarget.style.background = COLORS.bgHover)}
                onMouseLeave={e => (e.currentTarget.style.background = "")}>
                {row.map((cell, ci) => (
                  <td key={ci} className="px-3 py-2" style={{ color: COLORS.textPrimary }}>{cell}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
        {filtered.length === 0 && (
          <div className="text-center py-6" style={{ color: COLORS.textMuted }}>No results</div>
        )}
      </div>
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  Report Card Component
// ─────────────────────────────────────────────────────────────

function ReportCardView({ card, expanded: initExpanded = false }: { card: ReportCard; expanded?: boolean }) {
  const [expanded, setExpanded] = useState(initExpanded);

  const critAlerts = card.alerts?.filter(a => a.level === "critical").length ?? 0;
  const warnAlerts = card.alerts?.filter(a => a.level === "warning").length ?? 0;

  return (
    <Card className="mb-4">
      <button className="w-full text-left" onClick={() => setExpanded(e => !e)}>
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-3">
            <h3 style={{ color: COLORS.textPrimary }} className="font-semibold text-sm">{card.title}</h3>
            <Badge level="info" text={card.category} />
            {critAlerts > 0 && <Badge level="critical" text={`${critAlerts} critical`} />}
            {warnAlerts > 0 && <Badge level="warning" text={`${warnAlerts} warn`} />}
          </div>
          <ChevronRight size={14} style={{ color: COLORS.textMuted, transform: expanded ? "rotate(90deg)" : "", transition: "transform .2s" }} />
        </div>
      </button>

      {expanded && (
        <div className="mt-4 space-y-4">
          {/* Summary KPIs */}
          {card.summary && Object.keys(card.summary).length > 0 && (
            <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-2">
              {Object.entries(card.summary).map(([k, v]) => (
                <div key={k} className="rounded-lg p-2" style={{ background: COLORS.bg }}>
                  <p style={{ color: COLORS.textMuted }} className="text-xs capitalize">{k.replace(/_/g, " ")}</p>
                  <p style={{ color: COLORS.textPrimary }} className="font-bold text-sm truncate">{String(v)}</p>
                </div>
              ))}
            </div>
          )}

          {/* Charts */}
          {card.charts?.map((chart, i) => (
            <DynChart key={i} data={chart} />
          ))}

          {/* Tables */}
          {card.tables?.map((tbl, i) => (
            <DataTable key={i} table={tbl} />
          ))}

          {/* Alerts */}
          <AlertBanner alerts={card.alerts ?? []} />
        </div>
      )}
    </Card>
  );
}

// ─────────────────────────────────────────────────────────────
//  Service Health Grid
// ─────────────────────────────────────────────────────────────

function HealthScoreRing({ score }: { score: number }) {
  const color = score >= 80 ? COLORS.success : score >= 50 ? COLORS.warning : COLORS.danger;
  const r = 20, circ = 2 * Math.PI * r;
  const offset = circ - (score / 100) * circ;
  return (
    <svg width="54" height="54" viewBox="0 0 54 54">
      <circle cx="27" cy="27" r={r} fill="none" stroke={COLORS.border} strokeWidth="5" />
      <circle cx="27" cy="27" r={r} fill="none" stroke={color} strokeWidth="5"
        strokeDasharray={circ} strokeDashoffset={offset}
        strokeLinecap="round" transform="rotate(-90 27 27)" />
      <text x="27" y="31" textAnchor="middle" fill={color} fontSize="11" fontWeight="bold">{score}</text>
    </svg>
  );
}

function ServiceHealthGrid({ services }: { services: ServiceHealth[] }) {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
      {services.map(svc => (
        <Card key={svc.service_name} className="flex items-center gap-3">
          <HealthScoreRing score={svc.health_score} />
          <div className="flex-1 min-w-0">
            <p style={{ color: COLORS.textPrimary }} className="font-semibold text-sm truncate">{svc.service_name}</p>
            <div className="flex flex-wrap gap-x-3 gap-y-0.5 mt-1">
              <span style={{ color: COLORS.textSecondary }} className="text-xs">ERR {svc.error_rate_pct?.toFixed(1)}%</span>
              <span style={{ color: COLORS.textSecondary }} className="text-xs">P99 {svc.p99_ms?.toFixed(0)}ms</span>
              <span style={{ color: COLORS.textSecondary }} className="text-xs">Avail {svc.availability_pct?.toFixed(1)}%</span>
            </div>
            {svc.has_active_alert && (
              <Badge level="critical" text="ALERT ACTIVE" />
            )}
          </div>
        </Card>
      ))}
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  KPI Live Bar
// ─────────────────────────────────────────────────────────────

function KPILiveBar({ kpis }: { kpis: KPIResult[] }) {
  return (
    <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6 gap-3">
      {kpis.map(kpi => {
        const trendColor = kpi.trend_dir === "up" ? COLORS.success : kpi.trend_dir === "down" ? COLORS.danger : COLORS.textSecondary;
        const TIcon = kpi.trend_dir === "up" ? TrendingUp : kpi.trend_dir === "down" ? TrendingDown : Minus;
        return (
          <Card key={kpi.metric_id}>
            <p style={{ color: COLORS.textMuted }} className="text-xs truncate">{kpi.metric_id.replace(/_/g, " ")}</p>
            <p style={{ color: COLORS.textPrimary }} className="text-xl font-bold">{kpi.sum?.toFixed(0)}</p>
            <div className="flex items-center gap-1 mt-0.5">
              <TIcon size={11} style={{ color: trendColor }} />
              <span className="text-xs" style={{ color: trendColor }}>{kpi.delta_pct?.toFixed(1)}%</span>
            </div>
            {kpi.alert && <p style={{ color: COLORS.warning }} className="text-xs mt-1 truncate">⚠ {kpi.alert}</p>}
          </Card>
        );
      })}
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  Risk Matrix
// ─────────────────────────────────────────────────────────────

function RiskMatrixView({ risks }: { risks: Array<{ dimension: string; score: number; level: string; detail: string }> }) {
  return (
    <div className="space-y-2">
      {risks.map(r => {
        const color = RISK_COLORS[r.level] ?? COLORS.textSecondary;
        const pct = (r.score / 10) * 100;
        return (
          <div key={r.dimension} className="rounded-lg p-3" style={{ background: COLORS.bg }}>
            <div className="flex items-center justify-between mb-1">
              <span style={{ color: COLORS.textPrimary }} className="text-sm font-medium capitalize">{r.dimension.replace(/_/g, " ")}</span>
              <Badge level={r.level === "red" ? "critical" : r.level === "orange" ? "warning" : "info"} text={`${r.score.toFixed(1)}/10`} />
            </div>
            <div className="w-full rounded-full h-1.5 mb-1" style={{ background: COLORS.border }}>
              <div className="h-1.5 rounded-full transition-all" style={{ width: `${pct}%`, background: color }} />
            </div>
            <p style={{ color: COLORS.textSecondary }} className="text-xs">{r.detail}</p>
          </div>
        );
      })}
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  24-hour Demand Heatmap
// ─────────────────────────────────────────────────────────────

function HourHeatmap({ data }: { data: Array<{ hour: number; label: string; count: number }> }) {
  const max = Math.max(...data.map(d => d.count), 1);
  return (
    <div>
      <p style={{ color: COLORS.textSecondary }} className="text-xs mb-2">Trip Demand — 24-Hour Heatmap</p>
      <div className="grid grid-cols-12 gap-1">
        {data.map(d => {
          const intensity = d.count / max;
          const bg = `rgba(99,102,241,${0.1 + intensity * 0.9})`;
          return (
            <div key={d.hour} className="rounded text-center py-2 cursor-default transition-opacity hover:opacity-80"
              style={{ background: bg }} title={`${d.label}: ${d.count} trips`}>
              <span style={{ color: COLORS.textPrimary }} className="text-xs font-bold">{d.count > 0 ? d.count : ""}</span>
              <p style={{ color: COLORS.textMuted }} className="text-xs">{d.hour}h</p>
            </div>
          );
        })}
      </div>
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  Navigation
// ─────────────────────────────────────────────────────────────

type TabID = "overview" | "reports" | "observability" | "fraud" | "forecast" | "churn" | "audit" | "config";

const TABS: Array<{ id: TabID; label: string; icon: React.ElementType }> = [
  { id: "overview",      label: "Overview",       icon: Activity },
  { id: "reports",       label: "All Reports",    icon: BarChart2 },
  { id: "observability", label: "Observability",  icon: Server },
  { id: "fraud",         label: "Fraud & Risk",   icon: Shield },
  { id: "forecast",      label: "Forecast",       icon: TrendingUp },
  { id: "churn",         label: "Churn Radar",    icon: Users },
  { id: "audit",         label: "Perf Audit",     icon: Target },
  { id: "config",        label: "Config",         icon: Settings },
];

// ─────────────────────────────────────────────────────────────
//  Main App
// ─────────────────────────────────────────────────────────────

export default function App() {
  const [tab, setTab] = useState<TabID>("overview");
  const [reports, setReports] = useState<ReportCard[]>([]);
  const [kpis, setKpis] = useState<KPIResult[]>([]);
  const [services, setServices] = useState<ServiceHealth[]>([]);
  const [risks, setRisks] = useState<unknown[]>([]);
  const [heatmap, setHeatmap] = useState<unknown[]>([]);
  const [loading, setLoading] = useState(true);
  const [lastRefresh, setLastRefresh] = useState<Date>(new Date());
  const [search, setSearch] = useState("");
  const [categoryFilter, setCategoryFilter] = useState("all");
  const sseRef = useRef<EventSource | null>(null);

  const fetchAll = useCallback(async () => {
    setLoading(true);
    try {
      const [allReports, kpiData, healthData, riskData, heatData] = await Promise.allSettled([
        apiFetch<ReportCard[]>("/admin/reports"),
        apiFetch<KPIResult[]>("/admin/analytics/kpi?window=5m"),
        apiFetch<{ services: ServiceHealth[] }>("/admin/observability/services"),
        apiFetch<unknown[]>("/admin/analytics/risk-matrix"),
        apiFetch<unknown[]>("/admin/analytics/trip/heatmap"),
      ]);
      if (allReports.status === "fulfilled") setReports(allReports.value);
      if (kpiData.status === "fulfilled") setKpis(kpiData.value);
      if (healthData.status === "fulfilled") setServices(healthData.value.services ?? []);
      if (riskData.status === "fulfilled") setRisks(riskData.value);
      if (heatData.status === "fulfilled") setHeatmap(heatData.value as unknown[]);
      setLastRefresh(new Date());
    } catch (e) {
      console.error("fetch error", e);
    } finally {
      setLoading(false);
    }
  }, []);

  // SSE real-time updates
  useEffect(() => {
    const es = new EventSource(`${API_BASE}/admin/ws?api_key=${API_KEY}`);
    sseRef.current = es;
    es.onmessage = (event) => {
      try {
        const msg = JSON.parse(event.data);
        if (msg.type === "kpi_update") setKpis(msg.data);
      } catch {}
    };
    return () => { es.close(); };
  }, []);

  useEffect(() => { fetchAll(); }, [fetchAll]);

  // Auto-refresh every 30s
  useEffect(() => {
    const t = setInterval(fetchAll, 30_000);
    return () => clearInterval(t);
  }, [fetchAll]);

  const filteredReports = reports.filter(r => {
    const matchSearch = !search || r.title.toLowerCase().includes(search.toLowerCase());
    const matchCat = categoryFilter === "all" || r.category === categoryFilter;
    return matchSearch && matchCat;
  });

  const categories = ["all", ...Array.from(new Set(reports.map(r => r.category)))];

  // Find specific cards
  const getCard = (id: string) => reports.find(r => r.id === id);
  const executiveCard = getCard("executive-summary");
  const auditCard = getCard("performance-audit");
  const fraudCard = getCard("fraud-intelligence");
  const forecastCard = getCard("demand-forecast");
  const churnCard = getCard("churn-radar");

  // Global critical alert count
  const critCount = reports.reduce((n, r) => n + (r.alerts?.filter(a => a.level === "critical").length ?? 0), 0);

  return (
    <div style={{ background: COLORS.bg, minHeight: "100vh", color: COLORS.textPrimary }} className="font-sans">
      {/* ── Top Bar ── */}
      <div style={{ background: COLORS.bgCard, borderBottom: `1px solid ${COLORS.border}` }}
        className="sticky top-0 z-50 flex items-center justify-between px-6 py-3">
        <div className="flex items-center gap-3">
          <div className="p-1.5 rounded-lg" style={{ background: COLORS.primary }}>
            <Activity size={18} className="text-white" />
          </div>
          <div>
            <h1 className="font-bold text-sm" style={{ color: COLORS.textPrimary }}>Analytics Platform</h1>
            <p className="text-xs" style={{ color: COLORS.textMuted }}>Enterprise Intelligence Dashboard</p>
          </div>
        </div>
        <div className="flex items-center gap-3">
          {critCount > 0 && (
            <div className="flex items-center gap-1.5 px-2.5 py-1 rounded-full"
              style={{ background: COLORS.danger + "20", border: `1px solid ${COLORS.danger}40` }}>
              <Bell size={12} style={{ color: COLORS.danger }} />
              <span className="text-xs font-bold" style={{ color: COLORS.danger }}>{critCount} critical</span>
            </div>
          )}
          <p className="text-xs" style={{ color: COLORS.textMuted }}>
            {lastRefresh.toLocaleTimeString()}
          </p>
          <button onClick={fetchAll} className="p-1.5 rounded-lg transition-colors"
            style={{ background: COLORS.bgHover }}>
            <RefreshCw size={14} style={{ color: COLORS.textSecondary, animation: loading ? "spin 1s linear infinite" : "" }} />
          </button>
          <button className="p-1.5 rounded-lg" style={{ background: COLORS.bgHover }}>
            <Download size={14} style={{ color: COLORS.textSecondary }}
              onClick={() => window.open(`${API_BASE}/admin/reports/export/csv?api_key=${API_KEY}`)} />
          </button>
        </div>
      </div>

      <div className="flex">
        {/* ── Sidebar ── */}
        <aside style={{ background: COLORS.bgCard, borderRight: `1px solid ${COLORS.border}`, minHeight: "calc(100vh - 53px)" }}
          className="w-52 shrink-0 sticky top-[53px] self-start p-3 space-y-1">
          {TABS.map(t => {
            const active = tab === t.id;
            return (
              <button key={t.id} onClick={() => setTab(t.id)}
                className="w-full flex items-center gap-2.5 px-3 py-2 rounded-lg text-sm transition-colors"
                style={{
                  background: active ? COLORS.primary + "22" : "transparent",
                  color: active ? COLORS.primary : COLORS.textSecondary,
                  fontWeight: active ? 600 : 400,
                }}>
                <t.icon size={15} />
                {t.label}
              </button>
            );
          })}
        </aside>

        {/* ── Main ── */}
        <main className="flex-1 p-6 space-y-6 min-w-0">
          {/* ── OVERVIEW ── */}
          {tab === "overview" && (
            <>
              <SectionTitle icon={Activity} title="Platform Overview" sub="Real-time operational intelligence" />

              {/* KPI Live Bar */}
              {kpis.length > 0 && (
                <div>
                  <p style={{ color: COLORS.textSecondary }} className="text-xs uppercase tracking-widest mb-2">Live KPIs — 5min window</p>
                  <KPILiveBar kpis={kpis} />
                </div>
              )}

              {/* Risk Matrix + Executive Summary */}
              <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
                <Card>
                  <SectionTitle icon={Target} title="Operational Risk Matrix" />
                  {risks.length > 0 ? <RiskMatrixView risks={risks as never} /> : <p style={{ color: COLORS.textMuted }} className="text-sm">Loading...</p>}
                </Card>
                {executiveCard && (
                  <Card>
                    <SectionTitle icon={BarChart2} title="Executive Summary" />
                    <div className="grid grid-cols-2 gap-2">
                      {Object.entries(executiveCard.summary).slice(0, 12).map(([k, v]) => (
                        <div key={k} className="rounded-lg p-2" style={{ background: COLORS.bg }}>
                          <p style={{ color: COLORS.textMuted }} className="text-xs capitalize">{k.replace(/_/g, " ")}</p>
                          <p style={{ color: COLORS.textPrimary }} className="font-bold text-sm">{String(v)}</p>
                        </div>
                      ))}
                    </div>
                    <AlertBanner alerts={executiveCard.alerts ?? []} />
                  </Card>
                )}
              </div>

              {/* Heatmap */}
              {heatmap.length > 0 && (
                <Card>
                  <HourHeatmap data={heatmap as never} />
                </Card>
              )}

              {/* Service Health */}
              {services.length > 0 && (
                <div>
                  <SectionTitle icon={Server} title="Service Health" sub={`${services.length} services monitored`} />
                  <ServiceHealthGrid services={services.slice(0, 12)} />
                </div>
              )}
            </>
          )}

          {/* ── ALL REPORTS ── */}
          {tab === "reports" && (
            <>
              <SectionTitle icon={BarChart2} title="All Report Cards" sub={`${filteredReports.length} of ${reports.length} cards`} />
              <div className="flex flex-wrap gap-2 mb-4">
                <div className="flex items-center gap-1.5 rounded-lg px-3 py-1.5" style={{ background: COLORS.bgCard, border: `1px solid ${COLORS.border}` }}>
                  <Search size={12} style={{ color: COLORS.textMuted }} />
                  <input value={search} onChange={e => setSearch(e.target.value)}
                    placeholder="Search reports..." className="bg-transparent text-xs outline-none"
                    style={{ color: COLORS.textPrimary, width: 160 }} />
                </div>
                {categories.map(cat => (
                  <button key={cat} onClick={() => setCategoryFilter(cat)}
                    className="px-3 py-1.5 rounded-lg text-xs capitalize transition-colors"
                    style={{
                      background: categoryFilter === cat ? COLORS.primary + "33" : COLORS.bgCard,
                      color: categoryFilter === cat ? COLORS.primary : COLORS.textSecondary,
                      border: `1px solid ${categoryFilter === cat ? COLORS.primary : COLORS.border}`,
                    }}>
                    {cat}
                  </button>
                ))}
              </div>
              {filteredReports.map(card => (
                <ReportCardView key={card.id} card={card} expanded={false} />
              ))}
            </>
          )}

          {/* ── OBSERVABILITY ── */}
          {tab === "observability" && (
            <>
              <SectionTitle icon={Server} title="Observability" sub="Logs · Metrics · Traces · Errors · Infra · Alerts" />
              <ServiceHealthGrid services={services} />
              {reports.filter(r => r.category === "observability").map(card => (
                <ReportCardView key={card.id} card={card} expanded />
              ))}
            </>
          )}

          {/* ── FRAUD ── */}
          {tab === "fraud" && (
            <>
              <SectionTitle icon={Shield} title="Fraud & Risk Intelligence" sub="Multi-signal behavioral fraud scoring + revenue leakage" />
              {fraudCard && <ReportCardView card={fraudCard} expanded />}
              {reports.filter(r => ["fraud", "leakage"].includes(r.category)).map(card => (
                <ReportCardView key={card.id} card={card} expanded={false} />
              ))}
            </>
          )}

          {/* ── FORECAST ── */}
          {tab === "forecast" && (
            <>
              <SectionTitle icon={TrendingUp} title="Demand Forecast" sub="Holt-Winters double exponential smoothing" />
              {forecastCard && <ReportCardView card={forecastCard} expanded />}
              {reports.filter(r => r.category === "correlation").map(card => (
                <ReportCardView key={card.id} card={card} expanded />
              ))}
            </>
          )}

          {/* ── CHURN ── */}
          {tab === "churn" && (
            <>
              <SectionTitle icon={Users} title="Churn Radar" sub="Driver & user churn prediction with recommended actions" />
              {churnCard && <ReportCardView card={churnCard} expanded />}
              {reports.filter(r => r.category === "cohort").map(card => (
                <ReportCardView key={card.id} card={card} expanded />
              ))}
            </>
          )}

          {/* ── PERFORMANCE AUDIT ── */}
          {tab === "audit" && (
            <>
              <SectionTitle icon={Target} title="Performance Audit" sub="Cross-system SWOR analysis — Strengths · Weaknesses · Opportunities · Risks" />
              {auditCard ? (
                <>
                  <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 mb-4">
                    {[
                      { key: "performance_score", label: "Perf Score", icon: Star, color: COLORS.primary },
                      { key: "risks",             label: "Risks",      icon: AlertTriangle, color: COLORS.danger },
                      { key: "weaknesses",        label: "Weaknesses", icon: AlertCircle,   color: COLORS.warning },
                      { key: "strengths",         label: "Strengths",  icon: CheckCircle,   color: COLORS.success },
                    ].map(({ key, label, icon: Icon, color }) => (
                      <Card key={key}>
                        <div className="flex items-center gap-2 mb-1">
                          <Icon size={14} style={{ color }} />
                          <p style={{ color: COLORS.textSecondary }} className="text-xs">{label}</p>
                        </div>
                        <p style={{ color }} className="text-2xl font-bold">{String(auditCard.summary[key] ?? "—")}</p>
                      </Card>
                    ))}
                  </div>
                  <ReportCardView card={auditCard} expanded />
                </>
              ) : <p style={{ color: COLORS.textMuted }}>Loading audit data...</p>}
            </>
          )}

          {/* ── CONFIG ── */}
          {tab === "config" && (
            <>
              <SectionTitle icon={Settings} title="Runtime Configuration" sub="Update thresholds and feature flags without redeploying" />
              <ConfigPanel />
            </>
          )}
        </main>
      </div>
    </div>
  );
}

// ─────────────────────────────────────────────────────────────
//  Config Panel
// ─────────────────────────────────────────────────────────────

function ConfigPanel() {
  const [cfg, setCfg] = useState<Record<string, unknown>>({});
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    apiFetch<Record<string, unknown>>("/admin/config").then(setCfg).catch(console.error);
  }, []);

  const save = async () => {
    await fetch(`${API_BASE}/admin/config`, {
      method: "PUT",
      headers: { "Content-Type": "application/json", "X-Admin-API-Key": API_KEY },
      body: JSON.stringify(cfg),
    });
    setSaved(true);
    setTimeout(() => setSaved(false), 2000);
  };

  return (
    <Card>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        {Object.entries(cfg).map(([k, v]) => {
          if (typeof v === "boolean") return (
            <div key={k} className="flex items-center justify-between p-3 rounded-lg" style={{ background: COLORS.bg }}>
              <span style={{ color: COLORS.textPrimary }} className="text-sm capitalize">{k.replace(/_/g, " ")}</span>
              <button onClick={() => setCfg(c => ({ ...c, [k]: !v }))}
                className="w-10 h-5 rounded-full transition-colors relative"
                style={{ background: v ? COLORS.success : COLORS.border }}>
                <span className="absolute top-0.5 w-4 h-4 rounded-full bg-white transition-all"
                  style={{ left: v ? "calc(100% - 18px)" : "2px" }} />
              </button>
            </div>
          );
          if (typeof v === "number") return (
            <div key={k} className="p-3 rounded-lg" style={{ background: COLORS.bg }}>
              <label style={{ color: COLORS.textSecondary }} className="text-xs capitalize block mb-1">{k.replace(/_/g, " ")}</label>
              <input type="number" value={v}
                onChange={e => setCfg(c => ({ ...c, [k]: parseFloat(e.target.value) }))}
                className="w-full rounded-lg px-2 py-1 text-sm outline-none"
                style={{ background: COLORS.bgCard, color: COLORS.textPrimary, border: `1px solid ${COLORS.border}` }} />
            </div>
          );
          return null;
        })}
      </div>
      <button onClick={save}
        className="mt-4 px-5 py-2 rounded-lg text-sm font-semibold transition-colors"
        style={{ background: saved ? COLORS.success : COLORS.primary, color: "#fff" }}>
        {saved ? "✓ Saved" : "Save Configuration"}
      </button>
    </Card>
  );
}
