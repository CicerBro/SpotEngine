import { Form, Link } from '@inertiajs/react';
import { AlertTriangle, ArrowLeft } from 'lucide-react';
import { useId } from 'react';
import { focusFirstInvalid } from '@/components/account-field';
import { AdminLayout } from '@/layouts/admin-layout';

interface RecoveryProps {
    user: { id: number; username: string; display_name: string };
}

export default function Recovery({ user }: RecoveryProps) {
    const reasonId = useId();
    const reasonGuidanceId = `${reasonId}-guidance`;
    const reasonErrorId = `${reasonId}-error`;
    const verifiedId = useId();
    const verifiedErrorId = `${verifiedId}-error`;

    return (
        <AdminLayout
            title="Recover two-factor authentication"
            description="Reset a locked-out member’s authenticator after verifying their identity."
        >
            <div>
                <Link href="/admin/users" className="spot-back">
                    <ArrowLeft size={16} aria-hidden="true" /> Back to users
                </Link>
            </div>

            <section className="panel admin-card is-danger max-w-2xl" aria-labelledby="recovery-target">
                <div className="admin-card-header">
                    <div className="admin-danger-title">
                        <AlertTriangle size={16} aria-hidden="true" />
                        <h2 id="recovery-target">
                            {user.display_name || user.username}{' '}
                            <span className="muted font-mono text-xs font-normal">@{user.username}</span>
                        </h2>
                    </div>
                    <span className="status-pill is-danger">Security action</span>
                </div>

                <Form
                    action={`/admin/users/${user.id}/two-factor-recovery`}
                    method="post"
                    disableWhileProcessing
                    aria-labelledby="recovery-target"
                    onError={focusFirstInvalid}
                >
                    {({ errors, processing }) => (
                        <>
                            <div className="admin-card-body">
                                <p className="alert alert-error text-sm">
                                    Verify the account owner’s identity independently before proceeding. Resetting 2FA
                                    immediately revokes their recovery codes and active browser sessions and requires
                                    enrolling a new authenticator at next sign-in.
                                </p>
                                <div className="form-field">
                                    <label htmlFor={reasonId}>Reason for recovery</label>
                                    <p id={reasonGuidanceId} className="form-hint">
                                        Keep the audit note brief. Leave out passwords, credentials, and identity
                                        documents.
                                    </p>
                                    <textarea
                                        id={reasonId}
                                        className="field"
                                        name="reason"
                                        rows={3}
                                        maxLength={500}
                                        required
                                        aria-invalid={errors.reason ? 'true' : 'false'}
                                        aria-describedby={
                                            errors.reason ? `${reasonGuidanceId} ${reasonErrorId}` : reasonGuidanceId
                                        }
                                    />
                                    {errors.reason && (
                                        <p className="form-error" id={reasonErrorId}>
                                            {errors.reason}
                                        </p>
                                    )}
                                </div>
                                <div className="space-y-1">
                                    <label htmlFor={verifiedId} className="admin-checkbox">
                                        <input
                                            id={verifiedId}
                                            type="checkbox"
                                            name="verified"
                                            value="true"
                                            aria-invalid={errors.verified ? 'true' : 'false'}
                                            aria-describedby={errors.verified ? verifiedErrorId : undefined}
                                            required
                                        />
                                        <span>I independently verified the account owner’s identity.</span>
                                    </label>
                                    {errors.verified && (
                                        <p className="form-error" id={verifiedErrorId}>
                                            {errors.verified}
                                        </p>
                                    )}
                                </div>
                            </div>
                            <div className="admin-card-footer">
                                <Link className="btn" href="/admin/users">
                                    Cancel
                                </Link>
                                <button className="btn btn-danger" type="submit" disabled={processing}>
                                    {processing ? 'Resetting…' : 'Reset two-factor authentication'}
                                </button>
                            </div>
                        </>
                    )}
                </Form>
            </section>
        </AdminLayout>
    );
}
