import { Form, Link, usePage } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AuthLayout } from '@/layouts/auth-layout';
import type { SharedPageProps } from '@/types/page';

export default function Login({ loginMessage }: { loginMessage: string }) {
    const { flash, props } = usePage<SharedPageProps>();
    const status = typeof flash.status === 'string' ? flash.status : props.status;

    return (
        <AuthLayout title="Sign in" description="Use your username or email address.">
            {status && (
                <p className="alert" role="status">
                    {status}
                </p>
            )}
            <Form action="/login" method="post" className="stack" onError={focusFirstInvalid}>
                {({ errors, processing }) => (
                    <>
                        <AccountField
                            name="identity"
                            label="Username or email"
                            error={errors.identity}
                            autoComplete="username"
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
                            autoComplete="current-password"
                            required
                        />
                        <div className="flex flex-wrap items-center justify-between gap-3">
                            <label className="flex items-center gap-2">
                                <input name="remember" type="checkbox" value="1" />
                                Remember me
                            </label>
                            {props.passwordResetsEnabled && (
                                <Link href="/forgot-password" className="text-link">
                                    Forgot password?
                                </Link>
                            )}
                        </div>
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            Sign in
                        </button>
                    </>
                )}
            </Form>
            {loginMessage && <p className="alert">{loginMessage}</p>}
            {props.registrationOpen && (
                <p className="muted">
                    New to SpotEngine?{' '}
                    <Link href="/register" className="text-link">
                        Create an account
                    </Link>
                </p>
            )}
        </AuthLayout>
    );
}
