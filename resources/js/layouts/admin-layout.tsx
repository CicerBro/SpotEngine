import { Link, usePage } from '@inertiajs/react';
import { Activity, ShieldAlert, SlidersHorizontal, Trash2, Users } from 'lucide-react';
import type { ReactNode } from 'react';
import { PageHeader } from '@/components/page-header';
import { AppLayout } from '@/layouts/app-layout';

const navigation = [
    { href: '/admin', label: 'Operations', icon: Activity },
    { href: '/admin/users', label: 'Users', icon: Users },
    { href: '/admin/moderation', label: 'Moderation', icon: ShieldAlert },
    { href: '/admin/cleanup', label: 'Cleanup', icon: Trash2 },
    { href: '/admin/settings', label: 'Settings', icon: SlidersHorizontal },
] as const;

interface AdminLayoutProps {
    title: string;
    description?: string;
    actions?: ReactNode;
    children: ReactNode;
}

export function AdminLayout({ title, description, actions, children }: AdminLayoutProps) {
    const { url, flash } = usePage();
    const notice = flash.admin_notice;
    const path = url.split(/[?#]/, 1)[0].replace(/\/$/, '');

    return (
        <AppLayout title={title}>
            <div className="admin-shell stack">
                <nav aria-label="Administration" className="admin-tabs">
                    {navigation.map(({ href, label, icon: Icon }) => {
                        const active = path === href || (href !== '/admin' && path.startsWith(`${href}/`));

                        return (
                            <Link
                                key={href}
                                href={href}
                                className="admin-tab"
                                aria-current={active ? 'page' : undefined}
                            >
                                <Icon size={15} aria-hidden="true" />
                                <span>{label}</span>
                            </Link>
                        );
                    })}
                </nav>

                <PageHeader title={title} description={description} actions={actions} />

                {typeof notice === 'string' && (
                    <p className="alert" role="status">
                        {notice}
                    </p>
                )}

                {children}
            </div>
        </AppLayout>
    );
}
