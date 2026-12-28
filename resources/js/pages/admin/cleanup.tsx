import { Form, Link } from '@inertiajs/react';
import { AlertTriangle, Clock, HardDrive, History } from 'lucide-react';
import { useId } from 'react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AdminLayout } from '@/layouts/admin-layout';

const scheduled = [
    {
        scope: 'files',
        title: 'Cached files',
        description: 'Remove expired, damaged and orphaned image and NZB files.',
        icon: HardDrive,
    },
    {
        scope: 'downloads',
        title: 'Download history',
        description: 'Remove download history past its configured retention period.',
        icon: History,
    },
    {
        scope: 'runs',
        title: 'Run history',
        description: 'Remove finished runs past their configured retention period.',
        icon: Clock,
    },
] as const;

interface CleanupProps {
    nzb_days: number;
    image_days: number;
    download_days: number;
    run_days: number;
}

function period(days: number) {
    if (days <= 0) return 'no age limit';
    return days === 1 ? '1 day' : `${days} days`;
}

export default function Cleanup({ nzb_days, image_days, download_days, run_days }: CleanupProps) {
    const retention = {
        files: `NZBs · ${period(nzb_days)} / Images · ${period(image_days)}`,
        downloads: `History · ${period(download_days)}`,
        runs: `Finished runs · ${period(run_days)}`,
    };
    const confirmedId = useId();
    const confirmedErrorId = `${confirmedId}-error`;

    return (
        <AdminLayout
            title="Retention cleanup"
            description="Run scheduled maintenance tasks on demand or permanently prune older catalog spots."
        >
            <div className="grid gap-4 md:grid-cols-3">
                {scheduled.map(({ scope, title, description, icon: Icon }) => (
                    <section
                        key={scope}
                        className="panel admin-card flex flex-col"
                        aria-labelledby={`${scope}-heading`}
                    >
                        <Form
                            action="/admin/cleanup"
                            method="post"
                            className="flex flex-1 flex-col"
                            options={{ preserveScroll: true }}
                            aria-labelledby={`${scope}-heading`}
                        >
                            {({ processing, errors }) => (
                                <>
                                    <input type="hidden" name="scope" value={scope} />
                                    <div className="admin-card-body flex-1">
                                        <div className="admin-feature-title">
                                            <span className="profile-status-icon" aria-hidden="true">
                                                <Icon size={17} />
                                            </span>
                                            <h2 id={`${scope}-heading`}>{title}</h2>
                                        </div>
                                        <p className="muted text-sm">{description}</p>
                                        {errors.scope && <p className="form-error">{errors.scope}</p>}
                                    </div>
                                    <div className="admin-card-footer">
                                        <Link
                                            className="text-link text-xs"
                                            href="/admin/settings"
                                            aria-label={`Edit retention for ${title}. ${retention[scope]}`}
                                        >
                                            {retention[scope]}
                                        </Link>
                                        <button
                                            className="btn"
                                            type="submit"
                                            aria-label={`Run cleanup for ${title.toLowerCase()}`}
                                            disabled={processing}
                                        >
                                            {processing ? 'Pruning…' : 'Run cleanup'}
                                        </button>
                                    </div>
                                </>
                            )}
                        </Form>
                    </section>
                ))}
            </div>

            <section className="panel admin-card is-danger" aria-labelledby="spot-retention-heading">
                <div className="admin-card-header">
                    <div className="admin-danger-title">
                        <AlertTriangle size={16} aria-hidden="true" />
                        <h2 id="spot-retention-heading">Delete older spots</h2>
                    </div>
                    <span className="status-pill is-danger">Irreversible</span>
                </div>
                <Form
                    action="/admin/cleanup"
                    method="post"
                    resetOnSuccess={['confirmed']}
                    disableWhileProcessing
                    options={{ preserveScroll: true }}
                    aria-labelledby="spot-retention-heading"
                    onError={focusFirstInvalid}
                >
                    {({ processing, errors }) => (
                        <>
                            <input type="hidden" name="scope" value="spots" />
                            <div className="admin-card-body">
                                <p className="muted text-sm">
                                    Permanently delete spots older than the chosen number of days, together with their
                                    download history and cached files. Verified moderation records are kept.
                                </p>
                                <div className="max-w-44">
                                    <AccountField
                                        name="days"
                                        label="Age in days"
                                        type="number"
                                        min={1}
                                        max={36500}
                                        defaultValue={30}
                                        error={errors.days}
                                        required
                                    />
                                </div>
                                <div className="space-y-1">
                                    <label htmlFor={confirmedId} className="admin-checkbox">
                                        <input
                                            id={confirmedId}
                                            type="checkbox"
                                            name="confirmed"
                                            value="true"
                                            aria-invalid={errors.confirmed ? 'true' : 'false'}
                                            aria-describedby={errors.confirmed ? confirmedErrorId : undefined}
                                            required
                                        />
                                        <span>I confirm permanent removal of these spots from the catalog.</span>
                                    </label>
                                    {errors.confirmed && (
                                        <p className="form-error" id={confirmedErrorId}>
                                            {errors.confirmed}
                                        </p>
                                    )}
                                </div>
                            </div>
                            <div className="admin-card-footer">
                                <span className="admin-card-hint">
                                    Deleted spots cannot be restored without re-retrieving from Usenet.
                                </span>
                                <button className="btn btn-danger" type="submit" disabled={processing}>
                                    {processing ? 'Deleting…' : 'Delete spots'}
                                </button>
                            </div>
                        </>
                    )}
                </Form>
            </section>
        </AdminLayout>
    );
}
