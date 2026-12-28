import { Form, Link, usePage } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AuthLayout } from '@/layouts/auth-layout';

export default function ForgotPassword() {
    const { status } = usePage().flash;

    return (
        <AuthLayout title="Reset your password" description="Enter the email address you use for SpotEngine.">
            {typeof status === 'string' && (
                <p className="alert" role="status">
                    {status}
                </p>
            )}
            <Form action="/forgot-password" method="post" className="stack" onError={focusFirstInvalid}>
                {({ errors, processing }) => (
                    <>
                        <AccountField
                            name="email"
                            label="Email address"
                            error={errors.email}
                            type="email"
                            autoComplete="email"
                            autoCorrect="off"
                            autoCapitalize="none"
                            spellCheck={false}
                            maxLength={255}
                            required
                        />
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            {processing ? 'Requesting link…' : 'Send reset link'}
                        </button>
                    </>
                )}
            </Form>
            <Link href="/login" className="text-link">
                Back to sign in
            </Link>
        </AuthLayout>
    );
}
