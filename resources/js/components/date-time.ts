import { usePage } from '@inertiajs/react';
import { useMemo, useSyncExternalStore } from 'react';
import type { SharedPageProps } from '@/types/page';

function onWindowFocus(detect: () => void) {
    window.addEventListener('focus', detect);
    return () => window.removeEventListener('focus', detect);
}

export function useBrowserTimeZone() {
    return useSyncExternalStore(
        onWindowFocus,
        () => new Intl.DateTimeFormat().resolvedOptions().timeZone,
        () => undefined,
    );
}

function dateTimeFormatter(timeZone: string) {
    const options: Intl.DateTimeFormatOptions = {
        year: 'numeric',
        month: 'short',
        day: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
        timeZoneName: 'short',
    };
    try {
        return new Intl.DateTimeFormat(undefined, { ...options, timeZone });
    } catch {
        // An older browser may not recognize a zone saved on another device.
        return new Intl.DateTimeFormat(undefined, options);
    }
}

export function useDateTime() {
    const savedZone = usePage<SharedPageProps>().props.auth?.user?.time_zone;
    const browserZone = useBrowserTimeZone();
    const formatter = useMemo(
        () => (browserZone ? dateTimeFormatter(savedZone ?? browserZone) : null),
        [browserZone, savedZone],
    );

    return (timestamp: string) => {
        const date = new Date(timestamp);
        if (Number.isNaN(date.getTime())) return 'Unknown';
        return formatter ? formatter.format(date) : timestamp;
    };
}
