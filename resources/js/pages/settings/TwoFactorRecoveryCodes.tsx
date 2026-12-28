import { Form, Link } from '@inertiajs/react';
import { CopyButton } from '@/components/copy-button';
import { AuthLayout } from '@/layouts/auth-layout';

export default function TwoFactorRecoveryCodes({ codes }: { codes: string[] }) {
    return (
        <AuthLayout
            title="Recovery codes"
            description="Keep these codes somewhere safe. Each code can sign you in once if you lose access to your authenticator."
        >
            {codes.length > 0 ? (
                <div className="stack">
                    <ul
                        className="grid list-none gap-2 rounded-lg border border-line p-4 font-mono sm:grid-cols-2"
                        aria-label="Unused recovery codes"
                    >
                        {codes.map((code) => (
                            <li key={code}>{code}</li>
                        ))}
                    </ul>
                    <div>
                        <CopyButton value={codes.join('\n')} label="Copy recovery codes" />
                    </div>
                </div>
            ) : (
                <p className="alert" role="status">
                    You have no unused recovery codes.
                </p>
            )}
            <Form action="/settings/two-factor/recovery-codes" method="post" className="stack">
                {({ processing }) => (
                    <>
                        <p className="muted">Generating new codes invalidates all existing recovery codes.</p>
                        <button className="btn btn-primary justify-self-start" type="submit" disabled={processing}>
                            Generate new codes
                        </button>
                    </>
                )}
            </Form>
            <Link href="/settings/two-factor" className="text-link">
                Back to two-factor settings
            </Link>
        </AuthLayout>
    );
}
