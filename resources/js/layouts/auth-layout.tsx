import type { ReactNode } from 'react';
import { PageHeader } from '@/components/page-header';
import { AppLayout } from '@/layouts/app-layout';

interface AuthLayoutProps {
    children: ReactNode;
    title?: string;
    description?: string;
}

export function AuthLayout({ children, title, description }: AuthLayoutProps) {
    return (
        <AppLayout title={title} description={description} className="auth-main" guestActions={false}>
            <div className="auth-card panel panel-body">
                {title && <PageHeader title={title} description={description} />}
                {children}
            </div>
        </AppLayout>
    );
}
