import { Form, Link } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AuthLayout } from '@/layouts/auth-layout';

export default function TwoFactorChallenge() {
    return (
        <AuthLayout
            title="Two-factor authentication"
            description="Enter the code from your authenticator app or one of your recovery codes."
        >
            <Form action="/two-factor-challenge" method="post" className="stack" onError={focusFirstInvalid}>
                {({ errors, processing }) => (
                    <>
                        <AccountField
                            name="code"
                            label="Authenticator or recovery code"
                            error={errors.code}
                            autoComplete="one-time-code"
                            autoCorrect="off"
                            autoCapitalize="none"
                            spellCheck={false}
                            required
                        />
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            Verify code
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
