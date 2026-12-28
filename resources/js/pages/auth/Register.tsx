import { Form, Link } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AuthLayout } from '@/layouts/auth-layout';

export default function Register() {
    return (
        <AuthLayout title="Create an account">
            <Form action="/register" method="post" className="stack" onError={focusFirstInvalid}>
                {({ errors, processing }) => (
                    <>
                        <AccountField
                            name="username"
                            label="Username"
                            error={errors.username}
                            autoComplete="username"
                            autoCorrect="off"
                            autoCapitalize="none"
                            spellCheck={false}
                            required
                        />
                        <AccountField
                            name="display_name"
                            label="Display name"
                            error={errors.display_name}
                            autoComplete="name"
                            required
                        />
                        <AccountField
                            name="email"
                            label="Email"
                            error={errors.email}
                            type="email"
                            autoComplete="email"
                            autoCorrect="off"
                            autoCapitalize="none"
                            spellCheck={false}
                            required
                        />
                        <AccountField
                            name="password"
                            label="Password"
                            error={errors.password}
                            type="password"
                            autoComplete="new-password"
                            minLength={8}
                            required
                        />
                        <AccountField
                            name="password_confirmation"
                            label="Confirm password"
                            error={errors.password_confirmation}
                            type="password"
                            autoComplete="new-password"
                            required
                        />
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            Create account
                        </button>
                    </>
                )}
            </Form>
            <p className="muted">
                Already have an account?{' '}
                <Link href="/login" className="text-link">
                    Sign in
                </Link>
            </p>
        </AuthLayout>
    );
}
