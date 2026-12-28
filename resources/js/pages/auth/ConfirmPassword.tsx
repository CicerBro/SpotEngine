import { Form } from '@inertiajs/react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AuthLayout } from '@/layouts/auth-layout';

export default function ConfirmPassword() {
    return (
        <AuthLayout title="Confirm your password" description="Enter your password to continue to security settings.">
            <Form action="/confirm-password" method="post" className="stack" onError={focusFirstInvalid}>
                {({ errors, processing }) => (
                    <>
                        <AccountField
                            name="password"
                            label="Password"
                            error={errors.password}
                            type="password"
                            autoComplete="current-password"
                            required
                        />
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            Confirm password
                        </button>
                    </>
                )}
            </Form>
        </AuthLayout>
    );
}
