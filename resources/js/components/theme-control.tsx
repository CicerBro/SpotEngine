import { Monitor, Moon, Sun } from 'lucide-react';
import { useEffect, useState } from 'react';

type Theme = 'system' | 'light' | 'dark';

const icons = {
    system: Monitor,
    light: Sun,
    dark: Moon,
} as const;

const labels: Record<Theme, string> = {
    system: 'System',
    light: 'Light',
    dark: 'Dark',
};

const preferenceKey = 'spotengine-theme';
const colorSchemeQuery = '(prefers-color-scheme: dark)';

function readStoredTheme(): Theme {
    try {
        const stored = localStorage.getItem(preferenceKey);
        if (stored === 'light' || stored === 'dark') return stored;
    } catch {
        // Storage can be blocked in private browsing contexts.
    }
    return 'system';
}

function applyColorSchemeMeta(value: Theme) {
    const meta = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]');
    if (meta) {
        meta.content = value === 'system' ? 'light dark' : value;
    }
}

function nextTheme(current: Theme, systemScheme: 'light' | 'dark'): Theme {
    const cycle: readonly Theme[] = systemScheme === 'dark' ? ['system', 'light', 'dark'] : ['system', 'dark', 'light'];
    return cycle[(cycle.indexOf(current) + 1) % cycle.length];
}

export function ThemeControl() {
    const [theme, setTheme] = useState<Theme>('system');
    const [systemScheme, setSystemScheme] = useState<'light' | 'dark'>('light');

    useEffect(() => {
        const metaContent = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]')?.content;
        const initial: Theme = metaContent === 'light' || metaContent === 'dark' ? metaContent : readStoredTheme();
        setTheme(initial);
        applyColorSchemeMeta(initial);

        const media = window.matchMedia(colorSchemeQuery);
        const updateSystem = () => setSystemScheme(media.matches ? 'dark' : 'light');
        updateSystem();
        media.addEventListener('change', updateSystem);

        const onStorage = (event: StorageEvent) => {
            if (event.key !== preferenceKey && event.key !== null) return;
            const next: Theme = event.newValue === 'light' || event.newValue === 'dark' ? event.newValue : 'system';
            setTheme(next);
            applyColorSchemeMeta(next);
        };
        window.addEventListener('storage', onStorage);

        return () => {
            media.removeEventListener('change', updateSystem);
            window.removeEventListener('storage', onStorage);
        };
    }, []);

    const next = nextTheme(theme, systemScheme);
    const Icon = icons[theme];
    const currentLabel = theme === 'system' ? `System (${systemScheme})` : labels[theme];
    const label = `Theme: ${currentLabel}. Switch to ${labels[next].toLowerCase()}`;

    function cycle() {
        setTheme(next);
        applyColorSchemeMeta(next);

        try {
            if (next === 'system') {
                localStorage.removeItem(preferenceKey);
            } else {
                localStorage.setItem(preferenceKey, next);
            }
        } catch {
            // The chosen theme remains active when browser storage is blocked.
        }
    }

    return (
        <button type="button" className="icon-btn theme-control" aria-label={label} title={label} onClick={cycle}>
            <Icon size={16} aria-hidden="true" />
        </button>
    );
}
