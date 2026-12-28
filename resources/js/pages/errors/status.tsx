import { Link, usePage } from '@inertiajs/react';
import { ArrowLeft, CircleAlert } from 'lucide-react';
import { AppLayout } from '@/layouts/app-layout';
import type { SharedPageProps } from '@/types/page';

interface ErrorProps {
    error: { status: number; message: string };
}

export default function Status({ error }: ErrorProps) {
    const { props } = usePage<SharedPageProps>();
    const signedIn = Boolean(props.auth?.user?.id);
    const href = props.auth?.requires_two_factor_enrollment ? '/settings/two-factor' : signedIn ? '/' : '/login';
    const label = props.auth?.requires_two_factor_enrollment
        ? 'Account security'
        : signedIn
          ? 'Back to spots'
          : 'Sign in';
    const title = error.status === 404 ? 'Page not found' : error.message;

    return (
        <AppLayout title={title} className="auth-main">
            <section className="error-card panel panel-body">
                <CircleAlert size={25} aria-hidden="true" />
                <p className="eyebrow">Error {error.status}</p>
                <h1>{title}</h1>
                <Link className="btn btn-primary" href={href}>
                    <ArrowLeft size={16} aria-hidden="true" /> {label}
                </Link>
            </section>
        </AppLayout>
    );
}
