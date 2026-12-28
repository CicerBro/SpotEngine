import { Form, Link } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { CopyButton } from '@/components/copy-button';
import { AuthLayout } from '@/layouts/auth-layout';

interface TwoFactorProps {
    enabled: boolean;
    required: boolean;
    pending: { qr_code: string; secret: string } | null;
}

export default function TwoFactor({ enabled, required, pending }: TwoFactorProps) {
    return (
        <AuthLayout title="Two-factor authentication">
            {required && (
                <p className="alert" role="status">
                    Two-factor authentication was reset for this account. Set up your authenticator to continue.
                </p>
            )}
            {pending ? (
                <>
                    <p>Scan this QR code with your authenticator app or enter the setup key manually.</p>
                    <img
                        className="rounded-lg bg-white"
                        src={pending.qr_code}
                        width={176}
                        height={176}
                        alt="Authenticator setup QR code"
                    />
                    <div className="form-field">
                        <span className="muted">Setup key</span>
                        <code className="block break-all rounded-lg border border-line p-3 font-mono">
                            {pending.secret}
                        </code>
                        <div>
                            <CopyButton value={pending.secret} label="Copy setup key" />
                        </div>
                    </div>
                    <Form
                        action="/settings/two-factor/confirm"
                        method="post"
                        className="stack"
                        onError={focusFirstInvalid}
                    >
                        {({ errors, processing }) => (
                            <>
                                <AccountField
                                    name="code"
                                    label="Six-digit code"
                                    error={errors.code}
                                    autoComplete="one-time-code"
                                    autoCorrect="off"
                                    autoCapitalize="none"
                                    spellCheck={false}
                                    inputMode="numeric"
                                    pattern="[0-9]{6}"
                                    maxLength={6}
                                    required
                                />
                                <button className="btn btn-primary" type="submit" disabled={processing}>
                                    Confirm setup
                                </button>
                            </>
                        )}
                    </Form>
                    <Form action="/settings/two-factor" method="delete">
                        {({ processing }) => (
                            <button className="btn" type="submit" disabled={processing}>
                                Cancel setup
                            </button>
                        )}
                    </Form>
                </>
            ) : enabled ? (
                <>
                    <p className="muted">Your authenticator is required when you sign in.</p>
                    <div className="flex flex-wrap gap-3">
                        <Link className="btn btn-primary" href="/settings/two-factor/recovery-codes">
                            View recovery codes
                        </Link>
                        <Form action="/settings/two-factor" method="delete">
                            {({ processing }) => (
                                <button className="btn btn-danger" type="submit" disabled={processing}>
                                    Disable two-factor authentication
                                </button>
                            )}
                        </Form>
                    </div>
                </>
            ) : (
                <>
                    <p className="muted">Add an authenticator app to protect your account.</p>
                    <Form action="/settings/two-factor" method="post">
                        {({ processing }) => (
                            <button className="btn btn-primary" type="submit" disabled={processing}>
                                Set up authenticator
                            </button>
                        )}
                    </Form>
                </>
            )}
            {!required && (
                <Link href="/profile" className="text-link">
                    Back to profile
                </Link>
            )}
        </AuthLayout>
    );
}
