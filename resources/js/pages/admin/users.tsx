import { Form, Link, router, useHttp, usePage } from '@inertiajs/react';
import { KeyRound, Search, ShieldOff, Trash2, UserPlus, X } from 'lucide-react';
import { useEffect, useId, useRef, useState } from 'react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { AdminPagination, type AdminPaginationProps } from '@/components/admin-pagination';
import { ConfirmDialog, useDialogLightDismiss } from '@/components/confirm-dialog';
import { CopyButton } from '@/components/copy-button';
import { AdminLayout } from '@/layouts/admin-layout';
import type { SharedPageProps } from '@/types/page';

type User = {
    id: number;
    username: string;
    display_name: string;
    email: string;
    admin: boolean;
    active: boolean;
    has_password: boolean;
    two_factor_enabled: boolean;
    must_reenroll_two_factor: boolean;
    can_delete: boolean;
    can_rotate_api_key: boolean;
    can_recover: boolean;
};

interface UsersProps extends AdminPaginationProps {
    users: User[];
    search: string;
}

function userInitials(user: User) {
    return Array.from(user.display_name || user.username)
        .slice(0, 2)
        .join('')
        .toUpperCase();
}

function securityStatus(user: User) {
    if (user.must_reenroll_two_factor) {
        return { label: '2FA re-enroll', tone: 'is-warning' };
    }
    if (!user.has_password) {
        return { label: 'Awaiting setup', tone: 'is-warning' };
    }
    if (user.two_factor_enabled) {
        return { label: '2FA enabled', tone: 'is-success' };
    }
    return { label: 'Password only', tone: 'is-muted' };
}

function CreateAccountDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
    const { passwordResetsEnabled } = usePage<SharedPageProps>().props;
    const dialogRef = useRef<HTMLDialogElement>(null);
    const titleId = useId();
    const adminCheckId = useId();

    useDialogLightDismiss(dialogRef);

    useEffect(() => {
        const dialog = dialogRef.current;
        if (!dialog) return;

        if (open && !dialog.open) {
            dialog.showModal();
        } else if (!open && dialog.open) {
            dialog.close();
        }
    }, [open]);

    return (
        <dialog
            ref={dialogRef}
            className="admin-dialog"
            aria-labelledby={titleId}
            {...({ closedby: 'any' } as Record<string, unknown>)}
            onClose={onClose}
        >
            <div className="admin-dialog-header">
                <h2 id={titleId}>Create an account</h2>
                <button className="icon-btn" type="button" aria-label="Close" onClick={onClose}>
                    <X size={16} aria-hidden="true" />
                </button>
            </div>
            <Form
                action="/admin/users"
                method="post"
                resetOnSuccess
                disableWhileProcessing
                options={{ preserveScroll: true }}
                aria-labelledby={titleId}
                onSuccess={onClose}
                onError={focusFirstInvalid}
            >
                {({ errors, processing }) => (
                    <>
                        <div className="admin-dialog-body">
                            <div className="grid gap-4 sm:grid-cols-2">
                                <AccountField
                                    name="username"
                                    label="Username"
                                    error={errors.username}
                                    autoComplete="off"
                                    autoCorrect="off"
                                    autoCapitalize="none"
                                    spellCheck={false}
                                    required
                                />
                                <AccountField
                                    name="display_name"
                                    label="Display name"
                                    error={errors.display_name}
                                    autoComplete="off"
                                    required
                                />
                            </div>
                            <AccountField
                                name="email"
                                label="Email"
                                type="email"
                                error={errors.email}
                                autoComplete="off"
                                autoCorrect="off"
                                autoCapitalize="none"
                                spellCheck={false}
                                required
                            />
                            <AccountField
                                name="password"
                                label="Password (optional)"
                                type="password"
                                error={errors.password}
                                hint={
                                    passwordResetsEnabled
                                        ? 'Leave blank to let the owner set a password by email.'
                                        : 'Leave blank for API access only. Email password resets are disabled.'
                                }
                                autoComplete="new-password"
                            />
                            <label htmlFor={adminCheckId} className="admin-checkbox">
                                <input id={adminCheckId} type="checkbox" name="admin" value="true" />
                                <span>Grant administrator access</span>
                            </label>
                        </div>
                        <div className="admin-dialog-footer">
                            <button className="btn" type="button" onClick={onClose} disabled={processing}>
                                Cancel
                            </button>
                            <button className="btn btn-primary" type="submit" disabled={processing}>
                                {processing ? 'Creating account…' : 'Create account'}
                            </button>
                        </div>
                    </>
                )}
            </Form>
        </dialog>
    );
}

function RotateKeyDialog({ user, onClose }: { user: User; onClose: () => void }) {
    const dialogRef = useRef<HTMLDialogElement>(null);
    const titleId = useId();
    const { post, processing, response } = useHttp<Record<string, never>, { apiKey: string }>({});
    const [failed, setFailed] = useState(false);

    useEffect(() => {
        dialogRef.current?.showModal();
    }, []);

    async function rotate() {
        setFailed(false);
        try {
            await post(`/admin/users/${user.id}/api-key`);
        } catch {
            setFailed(true);
        }
    }

    return (
        <dialog
            ref={dialogRef}
            className="confirm-dialog"
            aria-labelledby={titleId}
            onCancel={(event) => {
                if (processing) event.preventDefault();
            }}
            onClose={onClose}
        >
            <div className="confirm-dialog-body">
                <h1 id={titleId} className="wrap-anywhere" aria-live="polite">
                    {response ? `New API key for @${user.username}` : `Rotate API key for @${user.username}?`}
                </h1>
                {response ? (
                    <>
                        <code className="bg-canvas border-line rounded-lg border p-3 text-sm break-all select-all">
                            {response.apiKey}
                        </code>
                        <p>Copy this key before closing. The old key no longer works.</p>
                    </>
                ) : (
                    <p>The current key will stop working immediately. Any clients using it will need the new key.</p>
                )}
                {failed && (
                    <div className="form-error" role="alert">
                        Couldn’t confirm the rotation. Check your connection before trying again.
                    </div>
                )}
                <div className="confirm-dialog-actions">
                    <button
                        className="btn"
                        type="button"
                        disabled={processing}
                        onClick={() => dialogRef.current?.close()}
                    >
                        {response ? 'Close' : 'Cancel'}
                    </button>
                    {response ? (
                        <CopyButton value={response.apiKey} label="Copy key" className="btn btn-primary" />
                    ) : (
                        <button className="btn btn-danger" type="button" disabled={processing} onClick={rotate}>
                            {processing ? 'Rotating…' : 'Rotate API key'}
                        </button>
                    )}
                </div>
            </div>
        </dialog>
    );
}

export default function Users({ users, search, previous, next }: UsersProps) {
    const searchId = useId();
    const [searchQuery, setSearchQuery] = useState(search);
    const [createOpen, setCreateOpen] = useState(false);
    const [pendingRotation, setPendingRotation] = useState<User | null>(null);
    const [pendingDelete, setPendingDelete] = useState<User | null>(null);
    const [deletingId, setDeletingId] = useState<number | null>(null);

    useEffect(() => {
        setSearchQuery(search);
    }, [search]);

    function confirmDelete() {
        if (!pendingDelete) return;
        const target = pendingDelete;
        setPendingDelete(null);
        router.delete(`/admin/users/${target.id}`, {
            preserveScroll: true,
            onStart: () => setDeletingId(target.id),
            onFinish: () => setDeletingId(null),
        });
    }

    return (
        <AdminLayout
            title="Users"
            description="Search accounts, create new members, or assist with two-factor recovery."
            actions={
                <button className="btn btn-primary" type="button" onClick={() => setCreateOpen(true)}>
                    <UserPlus size={15} aria-hidden="true" /> New user
                </button>
            }
        >
            <section className="panel admin-card" aria-labelledby="accounts-heading">
                <h2 id="accounts-heading" className="sr-only">
                    Account list
                </h2>
                <div className="admin-toolbar">
                    <search className="admin-search-wrap">
                        <Form action="/admin/users" method="get" className="admin-search-form">
                            <label htmlFor={searchId} className="sr-only">
                                Find an account by username or email
                            </label>
                            <div className="admin-search-input">
                                <Search size={15} aria-hidden="true" />
                                <input
                                    id={searchId}
                                    className="field"
                                    type="search"
                                    name="search"
                                    value={searchQuery}
                                    onChange={(event) => setSearchQuery(event.currentTarget.value)}
                                    placeholder="Search by username or email…"
                                    autoCorrect="off"
                                    autoCapitalize="none"
                                    spellCheck={false}
                                    maxLength={320}
                                />
                            </div>
                            <button className="btn" type="submit">
                                Search
                            </button>
                            {search && (
                                <Link className="btn btn-quiet" href="/admin/users">
                                    Clear
                                </Link>
                            )}
                        </Form>
                    </search>
                    <span className="admin-card-meta tabular-nums">
                        {users.length} {users.length === 1 ? 'account' : 'accounts'} shown
                    </span>
                </div>

                {users.length === 0 ? (
                    <p className="admin-empty">{search ? `No accounts matching "${search}".` : 'No accounts found.'}</p>
                ) : (
                    <div className="table-region" tabIndex={0} role="region" aria-labelledby="accounts-heading">
                        <table className="table admin-table">
                            <caption className="sr-only">User accounts</caption>
                            <thead>
                                <tr>
                                    <th scope="col">User</th>
                                    <th scope="col">Email</th>
                                    <th scope="col">Role</th>
                                    <th scope="col">Security</th>
                                    <th scope="col">Status</th>
                                    <th scope="col" className="num">
                                        Actions
                                    </th>
                                </tr>
                            </thead>
                            <tbody>
                                {users.map((user) => {
                                    const security = securityStatus(user);
                                    const hasActions = user.can_recover || user.can_rotate_api_key || user.can_delete;
                                    return (
                                        <tr key={user.id}>
                                            <th scope="row">
                                                <div className="admin-user-cell">
                                                    <span className="avatar" aria-hidden="true">
                                                        {userInitials(user)}
                                                    </span>
                                                    <div className="min-w-0">
                                                        <div className="truncate font-semibold">
                                                            {user.display_name || user.username}
                                                        </div>
                                                        <div className="muted truncate font-mono text-xs font-normal">
                                                            @{user.username}
                                                        </div>
                                                    </div>
                                                </div>
                                            </th>
                                            <td>{user.email}</td>
                                            <td>
                                                <span className={`status-pill ${user.admin ? 'is-info' : 'is-muted'}`}>
                                                    {user.admin ? 'Administrator' : 'Member'}
                                                </span>
                                            </td>
                                            <td>
                                                <span className={`status-pill ${security.tone}`}>{security.label}</span>
                                            </td>
                                            <td>
                                                <span
                                                    className={`status-pill ${user.active ? 'is-success' : 'is-muted'}`}
                                                >
                                                    {user.active ? 'Active' : 'Inactive'}
                                                </span>
                                            </td>
                                            <td className="num">
                                                {hasActions ? (
                                                    <div className="admin-row-actions">
                                                        {user.can_recover && (
                                                            <Link
                                                                className="btn"
                                                                href={`/admin/users/${user.id}/two-factor-recovery`}
                                                                aria-label={`Recover 2FA for ${user.username}`}
                                                            >
                                                                <ShieldOff size={14} aria-hidden="true" /> Recover 2FA
                                                            </Link>
                                                        )}
                                                        {user.can_rotate_api_key && (
                                                            <button
                                                                className="btn size-9 p-0"
                                                                type="button"
                                                                onClick={() => setPendingRotation(user)}
                                                                title="Rotate API key"
                                                                aria-label={`Rotate API key for ${user.username}`}
                                                            >
                                                                <KeyRound size={16} aria-hidden="true" />
                                                            </button>
                                                        )}
                                                        {user.can_delete && (
                                                            <button
                                                                className="btn btn-danger size-9 p-0"
                                                                type="button"
                                                                title="Delete account"
                                                                aria-label={`Delete ${user.username}`}
                                                                disabled={deletingId === user.id}
                                                                onClick={() => setPendingDelete(user)}
                                                            >
                                                                <Trash2 size={16} aria-hidden="true" />
                                                            </button>
                                                        )}
                                                    </div>
                                                ) : (
                                                    <span className="muted text-xs">—</span>
                                                )}
                                            </td>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </table>
                    </div>
                )}

                <AdminPagination previous={previous} next={next} />
            </section>

            <CreateAccountDialog open={createOpen} onClose={() => setCreateOpen(false)} />
            {pendingRotation && <RotateKeyDialog user={pendingRotation} onClose={() => setPendingRotation(null)} />}

            <ConfirmDialog
                open={pendingDelete !== null}
                title={pendingDelete ? `Delete account ${pendingDelete.username}?` : 'Delete account?'}
                description={
                    pendingDelete?.admin
                        ? 'This is an administrator. If you haven’t confirmed your password recently, you’ll be asked for it and then need to delete the account again. The deletion is recorded.'
                        : 'This permanently removes the account and its browser sessions.'
                }
                confirmLabel="Delete account"
                onConfirm={confirmDelete}
                onCancel={() => setPendingDelete(null)}
            />
        </AdminLayout>
    );
}
