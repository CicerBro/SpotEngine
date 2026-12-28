import { Form, Link, router, usePage } from '@inertiajs/react';
import { Eye, EyeOff, KeyRound, RotateCw, ShieldCheck } from 'lucide-react';
import { useCallback, useEffect, useId, useState } from 'react';
import { AccountField, focusFirstInvalid } from '@/components/account-field';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { CopyButton } from '@/components/copy-button';
import { useBrowserTimeZone } from '@/components/date-time';
import { AppLayout } from '@/layouts/app-layout';
import type { SharedPageProps } from '@/types/page';

type Props = {
    username: string;
    displayName: string;
    email: string;
    twoFactorEnabled: boolean;
};

function TimeZoneField({ saved, error }: { saved?: string | null; error?: string }) {
    const browserZone = useBrowserTimeZone();
    const supported = browserZone ? (Intl.supportedValuesOf?.('timeZone') ?? [browserZone]) : [];
    const zones = new Set(['UTC', ...supported]);
    if (saved) zones.add(saved);

    return (
        <div className="form-field">
            <label htmlFor="time-zone">Time zone</label>
            <select
                id="time-zone"
                name="time_zone"
                className="field"
                defaultValue={saved ?? ''}
                aria-invalid={Boolean(error)}
                aria-describedby={error ? 'time-zone-error' : 'time-zone-hint'}
            >
                <option value="">Use browser time zone</option>
                {Array.from(zones, (zone) => (
                    <option key={zone} value={zone}>
                        {zone.replaceAll('_', ' ')}
                    </option>
                ))}
            </select>
            <p className="form-hint" id="time-zone-hint">
                {browserZone && `Your browser uses ${browserZone.replaceAll('_', ' ')}.`}
            </p>
            {error && (
                <p className="form-error" id="time-zone-error">
                    {error}
                </p>
            )}
        </div>
    );
}

export default function Edit({ username, displayName, email, twoFactorEnabled }: Props) {
    const { flash, props } = usePage<SharedPageProps>();
    const status = flash.status;
    const shouldAutoReveal = flash.reveal_api_key === true;
    const isAdmin = props.auth?.user?.is_admin ?? false;
    const label = displayName || username;
    const initials = Array.from(label).slice(0, 2).join('').toUpperCase();

    const keyFieldId = useId();
    const [apiKey, setApiKey] = useState<string>();
    const [revealing, setRevealing] = useState(false);
    const [rotating, setRotating] = useState(false);
    const [confirmRotate, setConfirmRotate] = useState(false);
    const [keyNotice, setKeyNotice] = useState<string>();

    const revealKey = useCallback(async () => {
        setRevealing(true);
        setKeyNotice(undefined);
        try {
            const response = await fetch('/profile/api-key/value', {
                headers: { Accept: 'application/json' },
                cache: 'no-store',
            });
            if (response.status === 401 || response.status === 423) {
                router.visit('/profile/api-key');
                return;
            }
            if (!response.ok) {
                setKeyNotice('The API key is unavailable. Try again.');
                return;
            }
            const result: { apiKey: string } = await response.json();
            setApiKey(result.apiKey);
        } catch {
            setKeyNotice('The API key is unavailable. Try again.');
        } finally {
            setRevealing(false);
        }
    }, []);

    useEffect(() => {
        if (shouldAutoReveal) {
            void revealKey();
        }
    }, [shouldAutoReveal, revealKey]);

    function rotateKey() {
        setConfirmRotate(false);
        setApiKey(undefined);
        setKeyNotice(undefined);

        let shouldReveal = false;
        router.post(
            '/profile/api-key',
            {},
            {
                preserveScroll: true,
                onStart: () => setRotating(true),
                onSuccess: (page) => {
                    shouldReveal = page.component === 'profile/Edit';
                },
                onFinish: () => {
                    if (shouldReveal) {
                        void revealKey().finally(() => setRotating(false));
                    } else {
                        setRotating(false);
                    }
                },
            },
        );
    }

    return (
        <AppLayout title="Profile">
            <div className="profile-page stack">
                <header className="profile-hero">
                    <span className="avatar avatar-lg" aria-hidden="true">
                        {initials}
                    </span>
                    <div className="profile-hero-copy">
                        <div className="profile-hero-title">
                            <h1>{label}</h1>
                            <span className="badge">{isAdmin ? 'Admin' : 'Member'}</span>
                        </div>
                        <p className="profile-hero-meta">
                            <span className="font-mono">@{username}</span>
                            <span aria-hidden="true">·</span>
                            <span>{email}</span>
                        </p>
                    </div>
                </header>

                {typeof status === 'string' && (
                    <p className="alert" role="status">
                        {status}
                    </p>
                )}

                <div className="profile-rows">
                    <section className="profile-row" aria-labelledby="profile-account-heading">
                        <div className="profile-row-aside">
                            <h2 id="profile-account-heading">Account</h2>
                            <p>Your display name, sign-in email address and time zone.</p>
                        </div>

                        <Form
                            action="/profile"
                            method="patch"
                            className="panel profile-card"
                            aria-labelledby="profile-account-heading"
                            onError={focusFirstInvalid}
                        >
                            {({ errors, processing }) => (
                                <>
                                    <div className="profile-card-body">
                                        <div className="profile-field-row">
                                            <AccountField
                                                name="display_name"
                                                label="Display name"
                                                error={errors.display_name}
                                                defaultValue={displayName}
                                                autoComplete="name"
                                                maxLength={257}
                                                required
                                            />
                                            <AccountField
                                                name="email"
                                                label="Email address"
                                                error={errors.email}
                                                type="email"
                                                defaultValue={email}
                                                autoComplete="email"
                                                autoCorrect="off"
                                                autoCapitalize="none"
                                                spellCheck={false}
                                                maxLength={255}
                                                required
                                            />
                                        </div>
                                        <TimeZoneField saved={props.auth?.user?.time_zone} error={errors.time_zone} />
                                    </div>
                                    <div className="profile-card-footer">
                                        <span className="profile-card-hint">
                                            Changing your email requires password confirmation.
                                        </span>
                                        <button className="btn btn-primary" type="submit" disabled={processing}>
                                            {processing ? 'Saving…' : 'Save changes'}
                                        </button>
                                    </div>
                                </>
                            )}
                        </Form>
                    </section>

                    <section id="api-key" className="profile-row" aria-labelledby="profile-api-key-heading">
                        <div className="profile-row-aside">
                            <h2 id="profile-api-key-heading">Newznab API key</h2>
                            <p>Authenticate external indexers and download clients.</p>
                        </div>

                        <div className="panel profile-card">
                            <div className="profile-card-body">
                                {apiKey ? (
                                    <div className="form-field">
                                        <label htmlFor={keyFieldId}>API key</label>
                                        <div className="profile-key-field">
                                            <input
                                                id={keyFieldId}
                                                className="field font-mono"
                                                value={apiKey}
                                                readOnly
                                                onFocus={(event) => event.currentTarget.select()}
                                            />
                                            <CopyButton value={apiKey} label="Copy" className="btn btn-primary" />
                                            <button
                                                className="btn"
                                                type="button"
                                                disabled={revealing || rotating}
                                                onClick={() => {
                                                    setApiKey(undefined);
                                                    setKeyNotice(undefined);
                                                }}
                                            >
                                                <EyeOff size={15} aria-hidden="true" /> Hide
                                            </button>
                                        </div>
                                    </div>
                                ) : (
                                    <div className="profile-key-field">
                                        <div className="profile-key-masked" aria-hidden="true">
                                            <KeyRound size={15} />
                                            <span className="font-mono">••••••••••••••••••••••••••••••••••••••••</span>
                                        </div>
                                        <button
                                            className="btn"
                                            type="button"
                                            onClick={() => void revealKey()}
                                            disabled={revealing || rotating}
                                        >
                                            <Eye size={15} aria-hidden="true" /> {revealing ? 'Revealing…' : 'Reveal'}
                                        </button>
                                    </div>
                                )}

                                {keyNotice && (
                                    <p className="alert alert-error" role="status">
                                        {keyNotice}
                                    </p>
                                )}
                            </div>
                            <div className="profile-card-footer">
                                <span className="profile-card-hint">
                                    Keep this key private. Rotating replaces it immediately.
                                </span>
                                <button
                                    className="btn btn-danger"
                                    type="button"
                                    disabled={revealing || rotating}
                                    onClick={() => setConfirmRotate(true)}
                                >
                                    <RotateCw size={15} aria-hidden="true" /> {rotating ? 'Rotating…' : 'Rotate key'}
                                </button>
                            </div>
                        </div>
                    </section>

                    <section className="profile-row" aria-labelledby="profile-2fa-heading">
                        <div className="profile-row-aside">
                            <h2 id="profile-2fa-heading">Two-factor authentication</h2>
                            <p>Require an authenticator code when signing in.</p>
                        </div>

                        <div className="panel profile-card">
                            <div className="profile-card-body profile-status-row">
                                <span className="profile-status-icon" aria-hidden="true">
                                    <ShieldCheck size={18} />
                                </span>
                                <div className="profile-status-copy">
                                    <div className="profile-status-heading">
                                        <strong>Authenticator app</strong>
                                        <span
                                            className={
                                                twoFactorEnabled
                                                    ? 'profile-status-pill is-enabled'
                                                    : 'profile-status-pill'
                                            }
                                        >
                                            {twoFactorEnabled ? 'Enabled' : 'Not enabled'}
                                        </span>
                                    </div>
                                    <p>
                                        {twoFactorEnabled
                                            ? 'Your account is protected with six-digit codes and recovery codes.'
                                            : 'Set up an authenticator app for stronger sign-in protection.'}
                                    </p>
                                </div>
                                <Link className="btn" href="/settings/two-factor">
                                    {twoFactorEnabled ? 'Manage' : 'Set up'}
                                </Link>
                            </div>
                        </div>
                    </section>

                    <section className="profile-row" aria-labelledby="profile-password-heading">
                        <div className="profile-row-aside">
                            <h2 id="profile-password-heading">Password</h2>
                            <p>Use a strong password of at least 8 characters.</p>
                        </div>

                        <Form
                            action="/profile/password"
                            method="patch"
                            resetOnSuccess
                            className="panel profile-card"
                            aria-labelledby="profile-password-heading"
                            onError={focusFirstInvalid}
                        >
                            {({ errors, processing }) => (
                                <>
                                    <div className="profile-card-body">
                                        <AccountField
                                            name="current_password"
                                            label="Current password"
                                            error={errors.current_password}
                                            type="password"
                                            autoComplete="current-password"
                                            maxLength={1024}
                                            required
                                        />
                                        <div className="profile-field-row">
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
                                        </div>
                                    </div>
                                    <div className="profile-card-footer">
                                        <span className="profile-card-hint" />
                                        <button className="btn btn-primary" type="submit" disabled={processing}>
                                            {processing ? 'Updating…' : 'Update password'}
                                        </button>
                                    </div>
                                </>
                            )}
                        </Form>
                    </section>
                </div>
            </div>

            <ConfirmDialog
                open={confirmRotate}
                title="Rotate API key?"
                description="Your current key will stop working immediately. You will need to update every Newznab client that uses it."
                confirmLabel="Rotate key"
                onConfirm={rotateKey}
                onCancel={() => setConfirmRotate(false)}
            />
        </AppLayout>
    );
}
