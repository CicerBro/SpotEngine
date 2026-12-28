import { AdminPagination, type AdminPaginationProps } from '@/components/admin-pagination';
import { CopyButton } from '@/components/copy-button';
import { AdminLayout } from '@/layouts/admin-layout';

type Decision = {
    command_message_id: string;
    target_message_id: string;
    signer_id: string;
    trusted_global: boolean;
    disposition: string;
    command_at: string;
    recorded_at: string;
    decided_at: string | null;
};

interface ModerationProps extends AdminPaginationProps {
    decisions: Decision[];
}

const utcDate = new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });

function dispositionTone(disposition: string) {
    const normalized = disposition.toLowerCase();
    if (normalized === 'applied' || normalized === 'accepted') return 'is-success';
    if (normalized === 'rejected' || normalized === 'unauthorized' || normalized === 'invalid') return 'is-danger';
    if (normalized === 'pending' || normalized === 'deferred') return 'is-warning';
    return 'is-muted';
}

export default function Moderation({ decisions, previous, next }: ModerationProps) {
    return (
        <AdminLayout title="Moderation log" description="Verified moderation commands and their outcomes.">
            <section className="panel admin-card" aria-labelledby="moderation-heading">
                <div className="admin-card-header">
                    <h2 id="moderation-heading">Moderation decisions</h2>
                    {decisions.length > 0 && (
                        <span className="admin-card-meta tabular-nums">
                            {decisions.length} {decisions.length === 1 ? 'decision' : 'decisions'} shown
                        </span>
                    )}
                </div>
                {decisions.length === 0 ? (
                    <p className="admin-empty">No moderation commands recorded.</p>
                ) : (
                    <div className="table-region" tabIndex={0} role="region" aria-labelledby="moderation-heading">
                        <table className="table admin-table">
                            <caption className="sr-only">Verified moderation decisions</caption>
                            <thead>
                                <tr>
                                    <th scope="col">Message IDs</th>
                                    <th scope="col">Signer</th>
                                    <th scope="col">Outcome</th>
                                    <th scope="col">Timeline (UTC)</th>
                                </tr>
                            </thead>
                            <tbody>
                                {decisions.map((decision) => (
                                    <tr key={decision.command_message_id}>
                                        <td>
                                            <dl className="admin-id-list">
                                                <div className="admin-id-row">
                                                    <dt>Target</dt>
                                                    <dd className="font-mono">{decision.target_message_id}</dd>
                                                    <CopyButton
                                                        value={decision.target_message_id}
                                                        label=""
                                                        ariaLabel={`Copy target message ID ${decision.target_message_id}`}
                                                        className="admin-copy-btn"
                                                    />
                                                </div>
                                                <div className="admin-id-row">
                                                    <dt>Command</dt>
                                                    <dd className="font-mono">{decision.command_message_id}</dd>
                                                    <CopyButton
                                                        value={decision.command_message_id}
                                                        label=""
                                                        ariaLabel={`Copy command message ID ${decision.command_message_id}`}
                                                        className="admin-copy-btn"
                                                    />
                                                </div>
                                            </dl>
                                        </td>
                                        <td>
                                            <div className="admin-signer-cell">
                                                <div className="admin-id-row">
                                                    <span className="break-all font-mono text-xs">
                                                        {decision.signer_id}
                                                    </span>
                                                    <CopyButton
                                                        value={decision.signer_id}
                                                        label=""
                                                        ariaLabel={`Copy signer ID ${decision.signer_id}`}
                                                        className="admin-copy-btn"
                                                    />
                                                </div>
                                                {decision.trusted_global && (
                                                    <span className="status-pill is-info">Global moderator</span>
                                                )}
                                            </div>
                                        </td>
                                        <td>
                                            <span
                                                className={`status-pill capitalize ${dispositionTone(decision.disposition)}`}
                                            >
                                                {decision.disposition.replaceAll('_', ' ')}
                                            </span>
                                        </td>
                                        <td className="text-xs whitespace-nowrap tabular-nums">
                                            <dl className="admin-timeline">
                                                <div>
                                                    <dt>Posted</dt>
                                                    <dd>{utcDate.format(new Date(decision.command_at))}</dd>
                                                </div>
                                                <div>
                                                    <dt>Recorded</dt>
                                                    <dd>{utcDate.format(new Date(decision.recorded_at))}</dd>
                                                </div>
                                                {decision.decided_at && (
                                                    <div>
                                                        <dt>Decided</dt>
                                                        <dd>{utcDate.format(new Date(decision.decided_at))}</dd>
                                                    </div>
                                                )}
                                            </dl>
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
