import { Link, router } from '@inertiajs/react';
import { RefreshCw } from 'lucide-react';
import { useEffect, useState } from 'react';
import { AdminLayout } from '@/layouts/admin-layout';

type ProviderProgress = {
    provider: string;
    newsgroup: string;
    lag: number | null;
    last_success: string | null;
    last_outcome: string | null;
    last_finished_at: string | null;
};

type EnrichmentCount = { state: string; count: number };
type ReasonCount = { kind: 'rejected' | 'deleted'; reason: string; count: number };
type Run = {
    id: number;
    command: string;
    provider: string;
    newsgroup: string;
    started_at: string;
    finished_at: string | null;
    outcome: string;
    added: number;
    enriched: number;
    rejected: number;
    deleted: number;
    rejection_reasons: Record<string, number>;
    deletion_reasons: Record<string, number>;
};

interface DashboardProps {
    dashboard: {
        users: number;
        providers: ProviderProgress[];
        enrichment: EnrichmentCount[];
        reasons: ReasonCount[];
        recent_runs: Run[];
        failed_mail: number;
        download_errors: number;
    };
}

const counts = new Intl.NumberFormat('en');
const utcDate = new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });

const reasons: Record<string, string> = {
    missing_article: 'Missing article',
    missing_xml: 'Missing XML',
    malformed_xml: 'Malformed XML',
    unusable_nzb: 'Unusable NZB references',
    banned_poster: 'Banned poster',
    authorized_moderation: 'Authorized moderation',
};

function reasonLabel(reason: string) {
    return reasons[reason] ?? reason.replaceAll('_', ' ');
}

function outcomeTone(outcome: string) {
    const normalized = outcome.toLowerCase();
    if (normalized === 'success' || normalized === 'completed') return 'is-success';
    if (normalized === 'failed' || normalized === 'error') return 'is-danger';
    if (normalized === 'partial' || normalized === 'degraded') return 'is-warning';
    if (normalized === 'running') return 'is-info';
    return 'is-muted';
}

function formatDuration(startedAt: string, finishedAt: string | null) {
    if (!finishedAt) return null;
    const ms = Math.max(0, new Date(finishedAt).getTime() - new Date(startedAt).getTime());
    const seconds = Math.round(ms / 1000);
    if (seconds < 1) return '<1s';
    if (seconds < 60) return `${seconds}s`;
    const minutes = Math.floor(seconds / 60);
    const remSeconds = seconds % 60;
    if (minutes < 60) return remSeconds > 0 ? `${minutes}m ${remSeconds}s` : `${minutes}m`;
    const hours = Math.floor(minutes / 60);
    const remMinutes = minutes % 60;
    return remMinutes > 0 ? `${hours}h ${remMinutes}m` : `${hours}h`;
}

function formatRelative(iso: string, now: number | null) {
    if (now === null) return null;
    const seconds = Math.round((now - new Date(iso).getTime()) / 1000);
    if (seconds < 45) return 'just now';
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) return `${minutes}m ago`;
    const hours = Math.round(minutes / 60);
    if (hours < 48) return `${hours}h ago`;
    const days = Math.round(hours / 24);
    return `${days}d ago`;
}

function Timestamp({ iso, now }: { iso: string; now: number | null }) {
    const exact = `${utcDate.format(new Date(iso))} UTC`;
    const relative = formatRelative(iso, now);
    return (
        <time dateTime={iso} title={exact} className="admin-timestamp">
            <span>{relative ?? exact}</span>
            {relative && <span className="admin-timestamp-sub">{exact}</span>}
        </time>
    );
}

function RunCounts({ total, breakdown }: { total: number; breakdown: Record<string, number> }) {
    const entries = Object.entries(breakdown);
    return (
        <div className="admin-run-count">
            <span className={total > 0 ? 'font-semibold tabular-nums' : 'muted tabular-nums'}>
                {counts.format(total)}
            </span>
            {entries.length > 0 && (
                <ul className="admin-breakdown">
                    {entries.map(([reason, count]) => (
                        <li key={reason}>
                            {reasonLabel(reason)} · {counts.format(count)}
                        </li>
                    ))}
                </ul>
            )}
        </div>
    );
}

export default function Dashboard({ dashboard }: DashboardProps) {
    const [refreshing, setRefreshing] = useState(false);
    const [now, setNow] = useState<number | null>(null);

    useEffect(() => {
        setNow(Date.now());
    }, [dashboard]);

    const enrichment = new Map(dashboard.enrichment.map(({ state, count }) => [state, count]));
    const rejectionCounts = new Map(
        dashboard.reasons.filter(({ kind }) => kind === 'rejected').map(({ reason, count }) => [reason, count]),
    );
    const deletionCounts = new Map(
        dashboard.reasons.filter(({ kind }) => kind === 'deleted').map(({ reason, count }) => [reason, count]),
    );
    const outcomeReasons = new Set(dashboard.reasons.map(({ reason }) => reason));

    const enrichedCount = enrichment.get('enriched') ?? 0;
    const pendingCount = enrichment.get('pending') ?? 0;

    const kpis = [
        { label: 'Users', value: dashboard.users, tone: 'neutral', href: '/admin/users' },
        { label: 'Enriched spots', value: enrichedCount, tone: 'neutral', href: undefined },
        { label: 'Pending enrichment', value: pendingCount, tone: 'neutral', href: undefined },
        {
            label: 'Download errors · 7d',
            value: dashboard.download_errors,
            tone: dashboard.download_errors > 0 ? 'warning' : 'neutral',
            href: undefined,
        },
    ] as const;

    function formatMetric(value: number | undefined) {
        return typeof value === 'number' && Number.isFinite(value) ? counts.format(value) : '—';
    }

    function handleRefresh() {
        router.reload({
            only: ['dashboard'],
            onStart: () => setRefreshing(true),
            onFinish: () => setRefreshing(false),
        });
    }

    return (
        <AdminLayout
            title="Operations"
            description="Provider retrieval checkpoints, enrichment health, and recent pipeline runs."
            actions={
                <button className="btn" type="button" onClick={handleRefresh} disabled={refreshing}>
                    <RefreshCw size={15} className={refreshing ? 'animate-spin' : undefined} aria-hidden="true" />
                    {refreshing ? 'Refreshing…' : 'Refresh'}
                </button>
            }
        >
            {dashboard.failed_mail > 0 && (
                <p className="alert alert-error text-sm" role="alert">
                    {counts.format(dashboard.failed_mail)} failed mail {dashboard.failed_mail === 1 ? 'job' : 'jobs'} in
                    the queue.
                </p>
            )}

            <section aria-label="Pipeline health metrics">
                <div className="admin-kpi-grid">
                    {kpis.map(({ label, value, tone, href }) =>
                        href ? (
                            <Link key={label} href={href} className="panel admin-kpi admin-kpi-link" data-tone={tone}>
                                <span className="admin-kpi-label">{label}</span>
                                <span className="admin-kpi-value tabular-nums">{formatMetric(value)}</span>
                            </Link>
                        ) : (
                            <div key={label} className="panel admin-kpi" data-tone={tone}>
                                <span className="admin-kpi-label">{label}</span>
                                <span className="admin-kpi-value tabular-nums">{formatMetric(value)}</span>
                            </div>
                        ),
                    )}
                </div>
            </section>

            <div className="admin-split-grid">
                <section aria-labelledby="providers-title" className="panel admin-card">
                    <div className="admin-card-header">
                        <h2 id="providers-title">Provider retrieval</h2>
                        <span className="admin-card-meta tabular-nums">
                            {dashboard.providers.length}{' '}
                            {dashboard.providers.length === 1 ? 'checkpoint' : 'checkpoints'}
                        </span>
                    </div>
                    {dashboard.providers.length === 0 ? (
                        <p className="admin-empty">No provider runs recorded.</p>
                    ) : (
                        <div className="table-region" tabIndex={0} role="region" aria-labelledby="providers-title">
                            <table className="table admin-table">
                                <caption className="sr-only">Provider retrieval progress</caption>
                                <thead>
                                    <tr>
                                        <th scope="col">Provider</th>
                                        <th scope="col">Newsgroup</th>
                                        <th scope="col" className="num">
                                            Lag
                                        </th>
                                        <th scope="col">Last success</th>
                                        <th scope="col">Latest run</th>
                                    </tr>
                                </thead>
                                <tbody>
                                    {dashboard.providers.map((provider) => (
                                        <tr key={`${provider.provider}/${provider.newsgroup}`}>
                                            <th scope="row">{provider.provider}</th>
                                            <td className="font-mono text-xs">{provider.newsgroup}</td>
                                            <td className="num tabular-nums">
                                                {provider.lag === null ? (
                                                    <span className="muted">Unknown</span>
                                                ) : (
                                                    <span
                                                        className={
                                                            provider.lag > 0 ? 'admin-lag-warn font-semibold' : 'muted'
                                                        }
                                                    >
                                                        {counts.format(provider.lag)}
                                                    </span>
                                                )}
                                            </td>
                                            <td>
                                                {provider.last_success ? (
                                                    <Timestamp iso={provider.last_success} now={now} />
                                                ) : (
                                                    <span className="muted">Never</span>
                                                )}
                                            </td>
                                            <td>
                                                <div className="admin-run-outcome">
                                                    {provider.last_outcome ? (
                                                        <span
                                                            className={`status-pill capitalize ${outcomeTone(provider.last_outcome)}`}
                                                        >
                                                            {provider.last_outcome}
                                                        </span>
                                                    ) : (
                                                        <span className="muted">None</span>
                                                    )}
                                                    {provider.last_finished_at && (
                                                        <Timestamp iso={provider.last_finished_at} now={now} />
                                                    )}
                                                </div>
                                            </td>
                                        </tr>
                                    ))}
                                </tbody>
                            </table>
                        </div>
                    )}
                </section>

                <section aria-labelledby="outcomes-title" className="panel admin-card">
                    <div className="admin-card-header">
                        <h2 id="outcomes-title">Spot outcomes in retained runs</h2>
                    </div>
                    {outcomeReasons.size === 0 ? (
                        <p className="admin-empty">No spot rejections or deletions recorded.</p>
                    ) : (
                        <div className="table-region" tabIndex={0} role="region" aria-labelledby="outcomes-title">
                            <table className="table admin-table">
                                <caption className="sr-only">Spot rejection and deletion outcomes</caption>
                                <thead>
                                    <tr>
                                        <th scope="col">Reason</th>
                                        <th scope="col" className="num">
                                            Rejected
                                        </th>
                                        <th scope="col" className="num">
                                            Deleted
                                        </th>
                                    </tr>
                                </thead>
                                <tbody>
                                    {[...outcomeReasons].sort().map((reason) => {
                                        const rej = rejectionCounts.get(reason) ?? 0;
                                        const del = deletionCounts.get(reason) ?? 0;
                                        return (
                                            <tr key={reason}>
                                                <th scope="row">{reasonLabel(reason)}</th>
                                                <td className={`num tabular-nums ${rej === 0 ? 'muted' : ''}`}>
                                                    {counts.format(rej)}
                                                </td>
                                                <td className={`num tabular-nums ${del === 0 ? 'muted' : ''}`}>
                                                    {counts.format(del)}
                                                </td>
                                            </tr>
                                        );
                                    })}
                                </tbody>
                            </table>
                        </div>
                    )}
                </section>
            </div>

            <section aria-labelledby="runs-title" className="panel admin-card">
                <div className="admin-card-header">
                    <h2 id="runs-title">Recent retrieval and enrichment runs</h2>
                    {dashboard.recent_runs.length > 0 && (
                        <span className="admin-card-meta tabular-nums">Latest {dashboard.recent_runs.length}</span>
                    )}
                </div>
                {dashboard.recent_runs.length === 0 ? (
                    <p className="admin-empty">No runs recorded.</p>
                ) : (
                    <div className="table-region" tabIndex={0} role="region" aria-labelledby="runs-title">
                        <table className="table admin-table">
                            <caption className="sr-only">Recent retrieval and enrichment runs</caption>
                            <thead>
                                <tr>
                                    <th scope="col">Run</th>
                                    <th scope="col">Started</th>
                                    <th scope="col" className="num">
                                        Duration
                                    </th>
                                    <th scope="col">Outcome</th>
                                    <th scope="col" className="num">
                                        Added
                                    </th>
                                    <th scope="col" className="num">
                                        Enriched
                                    </th>
                                    <th scope="col" className="num">
                                        Rejected
                                    </th>
                                    <th scope="col" className="num">
                                        Deleted
                                    </th>
                                </tr>
                            </thead>
                            <tbody>
                                {dashboard.recent_runs.map((run) => {
                                    const duration = formatDuration(run.started_at, run.finished_at);
                                    return (
                                        <tr key={run.id}>
                                            <th scope="row">
                                                <span className="capitalize">{run.command}</span>
                                                {(run.provider || run.newsgroup) && (
                                                    <p className="muted mt-0.5 font-mono text-xs font-normal">
                                                        {[run.provider, run.newsgroup].filter(Boolean).join(' · ')}
                                                    </p>
                                                )}
                                            </th>
                                            <td>
                                                <Timestamp iso={run.started_at} now={now} />
                                            </td>
                                            <td className="num font-mono text-xs tabular-nums">
                                                {duration ?? <span className="muted">Running…</span>}
                                            </td>
                                            <td>
                                                <span className={`status-pill capitalize ${outcomeTone(run.outcome)}`}>
                                                    {run.outcome}
                                                </span>
                                            </td>
                                            <td className={`num tabular-nums ${run.added === 0 ? 'muted' : ''}`}>
                                                {counts.format(run.added)}
                                            </td>
                                            <td className={`num tabular-nums ${run.enriched === 0 ? 'muted' : ''}`}>
                                                {counts.format(run.enriched)}
                                            </td>
                                            <td className="num">
                                                <RunCounts total={run.rejected} breakdown={run.rejection_reasons} />
                                            </td>
                                            <td className="num">
                                                <RunCounts total={run.deleted} breakdown={run.deletion_reasons} />
                                            </td>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </table>
                    </div>
                )}
            </section>
        </AdminLayout>
    );
}
