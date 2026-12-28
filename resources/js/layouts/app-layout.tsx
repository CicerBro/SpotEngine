import { Form, Head, Link, usePage } from '@inertiajs/react';
import { ChevronDown, LayoutGrid, LogOut, ShieldCheck, UserRound } from 'lucide-react';
import { useCallback, useEffect, useId, useRef, useState, type ReactNode, type ToggleEvent } from 'react';
import { ThemeControl } from '@/components/theme-control';
import type { SharedPageProps } from '@/types/page';

interface AppLayoutProps {
    children: ReactNode;
    title?: string;
    description?: string;
    className?: string;
    guestActions?: boolean;
}

export function AppLayout({ children, title, description, className, guestActions = true }: AppLayoutProps) {
    const { props, url } = usePage<SharedPageProps>();
    const user = props.auth?.user?.id ? props.auth.user : null;
    const enrollmentRequired = props.auth?.requires_two_factor_enrollment ?? false;
    const menuId = useId();
    const triggerRef = useRef<HTMLButtonElement>(null);
    const popoverRef = useRef<HTMLDivElement>(null);
    const [popoverSupported, setPopoverSupported] = useState(true);
    const [menuOpen, setMenuOpen] = useState(false);
    const catalogUrl = enrollmentRequired ? '/settings/two-factor' : '/';
    const pagePath = url.split('?')[0];
    const accountName = user?.name || user?.username || 'Account';

    const positionFallback = useCallback(() => {
        const trigger = triggerRef.current;
        const popover = popoverRef.current;
        if (!trigger || !popover || CSS.supports('position-area: block-end')) return;

        const rect = trigger.getBoundingClientRect();
        const width = popover.offsetWidth || 228;
        const height = popover.offsetHeight || 160;
        const left = Math.max(12, Math.min(window.innerWidth - width - 12, rect.right - width));
        const below = rect.bottom + 8;
        const top = below + height <= window.innerHeight - 12 ? below : Math.max(12, rect.top - height - 8);
        popover.style.left = `${left}px`;
        popover.style.top = `${top}px`;
    }, []);

    useEffect(() => {
        setPopoverSupported(Object.hasOwn(HTMLElement.prototype, 'popover'));
    }, []);

    useEffect(() => {
        const popover = popoverRef.current;
        if (popover && popoverSupported) {
            try {
                if (popover.matches(':popover-open')) popover.hidePopover();
            } catch {
                // Ignore if popover is already closed.
            }
        }
        setMenuOpen(false);
    }, [url, popoverSupported]);

    useEffect(() => {
        if (popoverSupported || !menuOpen) return;

        const onPointerDown = (event: PointerEvent) => {
            if (
                event.target instanceof Node &&
                !popoverRef.current?.contains(event.target) &&
                !triggerRef.current?.contains(event.target)
            ) {
                setMenuOpen(false);
            }
        };
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                setMenuOpen(false);
                triggerRef.current?.focus();
            }
        };
        document.addEventListener('pointerdown', onPointerDown);
        document.addEventListener('keydown', onKeyDown);
        return () => {
            document.removeEventListener('pointerdown', onPointerDown);
            document.removeEventListener('keydown', onKeyDown);
        };
    }, [popoverSupported, menuOpen]);

    function handleToggle(event: ToggleEvent<HTMLDivElement>) {
        const isOpen = event.newState === 'open';
        setMenuOpen(isOpen);
        if (isOpen) {
            window.requestAnimationFrame(positionFallback);
        }
    }

    return (
        <>
            {title && <Head title={title} />}
            {description && (
                <Head>
                    <meta head-key="description" name="description" content={description} />
                </Head>
            )}
            <a className="skip-link" href="#main-content">
                Skip to content
            </a>
            <header className="site-header">
                <div className="site-header-inner">
                    <Link href={catalogUrl} className="brand" aria-label="SpotEngine home">
                        <img src="/spotengine-mark.svg" width="30" height="30" alt="" />
                        <span>
                            Spot<span>Engine</span>
                        </span>
                    </Link>
                    {user && !enrollmentRequired && (
                        <nav className="primary-nav" aria-label="Main">
                            <Link
                                href="/"
                                aria-current={
                                    pagePath === '/' ? 'page' : pagePath.startsWith('/spots/') ? 'location' : undefined
                                }
                            >
                                <LayoutGrid size={15} aria-hidden="true" />
                                <span>Browse</span>
                            </Link>
                            {user.is_admin && (
                                <Link
                                    href="/admin"
                                    aria-current={
                                        pagePath === '/admin' || pagePath.startsWith('/admin/') ? 'page' : undefined
                                    }
                                >
                                    <ShieldCheck size={16} aria-hidden="true" />
                                    <span>Admin</span>
                                </Link>
                            )}
                        </nav>
                    )}
                    <div className="site-header-actions">
                        <ThemeControl />
                        {user ? (
                            <div className="account-menu">
                                <button
                                    ref={triggerRef}
                                    type="button"
                                    className="account-trigger"
                                    popoverTarget={popoverSupported ? menuId : undefined}
                                    aria-expanded={menuOpen}
                                    aria-controls={menuId}
                                    aria-label="Account menu"
                                    onClick={
                                        popoverSupported
                                            ? undefined
                                            : () => {
                                                  setMenuOpen((prev) => {
                                                      const next = !prev;
                                                      if (next) window.requestAnimationFrame(positionFallback);
                                                      return next;
                                                  });
                                              }
                                    }
                                >
                                    <span className="avatar" aria-hidden="true">
                                        {Array.from(accountName).slice(0, 2).join('').toUpperCase()}
                                    </span>
                                    <span className="account-trigger-name">{accountName}</span>
                                    <ChevronDown size={14} aria-hidden="true" />
                                </button>
                                <div
                                    id={menuId}
                                    ref={popoverRef}
                                    popover={popoverSupported ? 'auto' : undefined}
                                    className="account-popover"
                                    data-fallback-open={!popoverSupported && menuOpen ? 'true' : undefined}
                                    hidden={!popoverSupported && !menuOpen}
                                    onToggle={handleToggle}
                                >
                                    <div className="account-identity">
                                        <strong>{accountName}</strong>
                                        <span>@{user.username}</span>
                                    </div>
                                    {!enrollmentRequired && (
                                        <Link href="/profile">
                                            <UserRound size={16} aria-hidden="true" /> Profile
                                        </Link>
                                    )}
                                    <Form method="post" action="/logout">
                                        {({ processing }) => (
                                            <button type="submit" disabled={processing}>
                                                <LogOut size={16} aria-hidden="true" /> Sign out
                                            </button>
                                        )}
                                    </Form>
                                </div>
                            </div>
                        ) : guestActions ? (
                            <>
                                <Link href="/login" className="btn btn-quiet">
                                    Sign in
                                </Link>
                                {props.registrationOpen && (
                                    <Link href="/register" className="btn btn-primary guest-register">
                                        Create account
                                    </Link>
                                )}
                            </>
                        ) : null}
                    </div>
                </div>
            </header>
            <main id="main-content" tabIndex={-1} className={className ? `site-main ${className}` : 'site-main'}>
                {children}
            </main>
        </>
    );
}
