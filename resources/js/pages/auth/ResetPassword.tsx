import { Form, Link } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AuthLayout } from '@/layouts/auth-layout';

type Props = { expired: true } | { expired?: false; email: string; token: string };

export default function ResetPassword(props: Props) {
    if (props.expired) {
        return (
            <AuthLayout title="Reset link expired" description="Request a new link to choose a password.">
                <Link className="btn btn-primary" href="/forgot-password">
                    Request a new link
                </Link>
            </AuthLayout>
        );
    }

    return (
        <AuthLayout title="Choose a password">
            <Form action="/reset-password" method="post" className="stack" onError={focusFirstInvalid}>
                {({ errors, processing }) => (
                    <>
                        <input type="hidden" name="token" value={props.token} />
                        {errors.token && (
                            <p className="alert alert-error" role="alert">
                                {errors.token}
                            </p>
                        )}
                        <AccountField
                            name="email"
                            label="Email address"
                            error={errors.email}
                            type="email"
                            value={props.email}
                            autoComplete="username"
                            readOnly
                        />
                        <AccountField
                            name="password"
                            label="New password"
                            error={errors.password}
                            type="password"
                            autoComplete="new-password"
                            minLength={8}
                            maxLength={1024}
                            required
                        />
                        <AccountField
                            name="password_confirmation"
                            label="Confirm new password"
                            error={errors.password_confirmation}
                            type="password"
                            autoComplete="new-password"
                            required
                        />
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            {processing ? 'Saving password…' : 'Set password'}
                        </button>
                    </>
                )}
            </Form>
            <Link href="/forgot-password" className="text-link">
                Request a new link
            </Link>
        </AuthLayout>
    );
}
