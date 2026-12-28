import { Form } from '@inertiajs/react';
import { RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { focusFirstInvalid } from '@/components/account-field';
import { AdminPagination, type AdminPaginationProps } from '@/components/admin-pagination';
import { AdminLayout } from '@/layouts/admin-layout';

const fields = {
    batch_size: {
        label: 'Batch size',
        hint: 'Articles per full retrieval batch or spots per enrichment batch.',
        max: 10000,
        unit: undefined,
    },
    overview_batch_size: {
        label: 'Overview batch size',
        hint: 'Articles per batch for overview scans and moderation replay.',
        max: 50000,
        unit: undefined,
    },
    enrich_limit: {
        label: 'Scheduled enrichment limit',
        hint: 'Maximum spots per scheduled run, including retries. Manual runs drain the queue unless you pass --limit.',
        max: 100000,
        unit: undefined,
    },
    retry_limit: {
        label: 'Retry limit',
        hint: 'Maximum due retries within each enrichment run.',
        max: 100000,
        unit: undefined,
    },
    nzb_days: {
        label: 'NZB cache',
        hint: 'Days to keep downloaded NZBs on the server.',
        max: 36500,
        unit: 'days',
    },
    image_days: {
        label: 'Image cache',
        hint: 'Days to keep images on the server. Browser caching is separate.',
        max: 36500,
        unit: 'days',
    },
    download_days: {
        label: 'Download history',
        hint: 'Days to keep each user’s download records.',
        max: 36500,
        unit: 'days',
    },
    run_days: {
        label: 'Run history',
        hint: 'Days to keep completed retrieval and enrichment runs.',
        max: 36500,
        unit: 'days',
    },
};

type Key = keyof typeof fields;

const columns = [
    {
        groups: [
            { title: 'Retrieval', keys: ['batch_size', 'overview_batch_size'] as const },
            { title: 'Enrichment', keys: ['enrich_limit', 'retry_limit'] as const },
        ],
    },
    {
        groups: [
            { title: 'Cache retention', keys: ['nzb_days', 'image_days'] as const },
            { title: 'History retention', keys: ['download_days', 'run_days'] as const },
        ],
    },
] as const;

type Change = {
    id: number;
    username: string;
    setting: Key;
    old_value: number;
    new_value: number;
    reset: boolean;
    created_at: string;
};

interface SettingsProps extends AdminPaginationProps {
    defaults: Record<Key, number>;
    overrides: Record<Key, number | null>;
    changes: Change[];
}

const utcDate = new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });

export default function Settings({ defaults, overrides, changes, previous, next }: SettingsProps) {
    const [edits, setEdits] = useState<Partial<Record<Key, string | null>>>({});
    const patch: Partial<Record<Key, number | null>> = {};
    const shorter: string[] = [];
    for (const key of Object.keys(edits) as Key[]) {
        const input = edits[key];
        const value = input === null ? null : Number(input);
        const current = overrides[key] ?? defaults[key];
        if (value === overrides[key] || (overrides[key] === null && value === current)) continue;
        patch[key] = value;
        const nextValue = value ?? defaults[key];
        if (key.endsWith('_days') && nextValue > 0 && (current <= 0 || nextValue < current)) {
            shorter.push(fields[key].label);
        }
    }

    const pendingCount = Object.keys(patch).length;

    return (
        <AdminLayout
            title="Settings"
            description="Changes apply when the next run starts. Active runs keep their current settings."
        >
            <Form
                action="/admin/settings"
                method="patch"
                className="panel admin-card"
                options={{ preserveScroll: true }}
                transform={() => patch}
                onSuccess={() => setEdits({})}
                onError={focusFirstInvalid}
                disableWhileProcessing
            >
                {({ processing, errors }) => (
                    <>
                        <div className="admin-settings-columns">
                            {columns.map((column, colIndex) => (
                                <div key={colIndex} className="admin-settings-col">
                                    {column.groups.map(({ title, keys }) => (
                                        <section key={title} className="admin-settings-group" aria-label={title}>
                                            <div className="admin-settings-group-header">
                                                <h2>{title}</h2>
                                            </div>
                                            <div className="admin-settings-list">
                                                {keys.map((key) => {
                                                    const { label, hint, max, unit } = fields[key];
                                                    const edit = edits[key] === undefined ? overrides[key] : edits[key];
                                                    const inherited = edit === null;
                                                    const error = errors[key];
                                                    const inputId = `setting-${key}`;
                                                    const hintId = `${inputId}-hint`;
                                                    const errorId = `${inputId}-error`;
                                                    const describedBy = error ? `${hintId} ${errorId}` : hintId;

                                                    return (
                                                        <div key={key} className="admin-setting-row">
                                                            <div className="admin-setting-copy">
                                                                <div className="admin-setting-title">
                                                                    <label htmlFor={inputId}>{label}</label>
                                                                    {!inherited && (
                                                                        <span className="status-pill is-info">
                                                                            Custom
                                                                        </span>
                                                                    )}
                                                                </div>
                                                                <p id={hintId} className="admin-setting-hint">
                                                                    {hint}
                                                                </p>
                                                                {error && (
                                                                    <p id={errorId} className="form-error">
                                                                        {error}
                                                                    </p>
                                                                )}
                                                            </div>

                                                            <div className="admin-setting-control">
                                                                <div className="admin-setting-input-wrap">
                                                                    <input
                                                                        id={inputId}
                                                                        className={`field admin-setting-input tabular-nums ${unit ? 'has-unit' : ''}`}
                                                                        type="number"
                                                                        name={key}
                                                                        required
                                                                        min={inherited ? undefined : 1}
                                                                        max={inherited ? undefined : max}
                                                                        value={edit ?? defaults[key]}
                                                                        aria-invalid={error ? 'true' : undefined}
                                                                        aria-describedby={describedBy}
                                                                        onChange={(event) =>
                                                                            setEdits({
                                                                                ...edits,
                                                                                [key]: event.currentTarget.value,
                                                                            })
                                                                        }
                                                                    />
                                                                    {unit && (
                                                                        <span
                                                                            className="admin-setting-unit"
                                                                            aria-hidden="true"
                                                                        >
                                                                            {unit}
                                                                        </span>
                                                                    )}
                                                                </div>
                                                                <div className="admin-setting-meta">
                                                                    <span className="muted tabular-nums">
                                                                        Default {defaults[key].toLocaleString()}
                                                                    </span>
                                                                    {!inherited && (
                                                                        <button
                                                                            type="button"
                                                                            className="admin-reset-btn"
                                                                            aria-label={`Reset ${label.toLowerCase()} to default`}
                                                                            onClick={() =>
                                                                                setEdits({ ...edits, [key]: null })
                                                                            }
                                                                        >
                                                                            <RotateCcw size={11} aria-hidden="true" />{' '}
                                                                            Reset
                                                                        </button>
                                                                    )}
                                                                </div>
                                                            </div>
                                                        </div>
                                                    );
                                                })}
                                            </div>
                                        </section>
                                    ))}
                                </div>
                            ))}
                        </div>

                        {shorter.length > 0 && (
                            <div className="admin-settings-warning">
                                <p role="alert" className="alert alert-error text-sm">
                                    The next daily or manual cleanup will permanently delete older data for{' '}
                                    {shorter.join(', ')}.
                                </p>
                            </div>
                        )}

                        <div className="admin-card-footer">
                            <span className="admin-card-hint">
                                {pendingCount > 0
                                    ? `${pendingCount} unsaved ${pendingCount === 1 ? 'change' : 'changes'}`
                                    : 'No pending changes.'}
                            </span>
                            <div className="flex flex-wrap gap-2">
                                <button
                                    type="button"
                                    className="btn"
                                    disabled={!Object.keys(edits).length || processing}
                                    onClick={() => setEdits({})}
                                >
                                    Discard
                                </button>
                                <button
                                    type="submit"
                                    className="btn btn-primary"
                                    disabled={!pendingCount || processing}
                                >
                                    {processing ? 'Saving…' : 'Save changes'}
                                </button>
                            </div>
                        </div>
                    </>
                )}
            </Form>

            <section className="panel admin-card" aria-labelledby="history-heading">
                <div className="admin-card-header">
                    <h2 id="history-heading">Change history</h2>
                    {changes.length > 0 && (
                        <span className="admin-card-meta tabular-nums">
                            {changes.length} {changes.length === 1 ? 'change' : 'changes'} shown
                        </span>
                    )}
                </div>
                {changes.length === 0 ? (
                    <p className="admin-empty">No settings have been changed.</p>
                ) : (
                    <div className="table-region" tabIndex={0} role="region" aria-labelledby="history-heading">
                        <table className="table admin-table">
                            <caption className="sr-only">Settings change history</caption>
                            <thead>
                                <tr>
                                    <th scope="col">Time (UTC)</th>
                                    <th scope="col">Administrator</th>
                                    <th scope="col">Setting</th>
                                    <th scope="col" className="num">
                                        Previous
                                    </th>
                                    <th scope="col" className="num">
                                        New
                                    </th>
                                </tr>
                            </thead>
                            <tbody>
                                {changes.map((change) => (
                                    <tr key={change.id}>
                                        <td className="whitespace-nowrap tabular-nums">
                                            {utcDate.format(new Date(change.created_at))}
                                        </td>
                                        <td className="font-mono text-xs">{change.username}</td>
                                        <th scope="row">{fields[change.setting].label}</th>
                                        <td className="num muted tabular-nums">{change.old_value.toLocaleString()}</td>
                                        <td className="num tabular-nums">
                                            <span className="inline-flex items-center justify-end gap-2">
                                                <span>{change.new_value.toLocaleString()}</span>
                                                {change.reset && <span className="status-pill is-muted">Default</span>}
                                            </span>
                                        </td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                    </div>
                )}
                <AdminPagination previous={previous} next={next} />
            </section>
        </AdminLayout>
    );
}
