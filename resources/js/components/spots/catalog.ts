export interface SpotRow {
    id: string;
    title: string;
    poster: string;
    tag: string;
    posted_at: string;
    size: number;
    category_code: string;
    category_label: string;
    badge_label: string;
    genre_label: string;
    subcategories: string[];
    has_nzb: boolean;
    is_unread: boolean;
    detail_url: string;
    preview_url: string;
    nzb_url: string | null;
}

export interface CategoryRoot {
    code: string;
    name: string;
    facets: {
        group: string;
        type: string;
        name: string;
        choices: { code: string; name: string }[];
    }[];
}

export interface Filters {
    q: string;
    search_in: 'title' | 'description' | 'both';
    cat: string;
    subcat: string[];
    new: boolean;
    per_page: number;
    poster: string;
    tag: string;
}

export const catalogVisit = { only: ['filters', 'unread_count'], reset: ['spots'] };

export function catalogUrl(filters: Partial<Filters> = {}, path = '/') {
    const params = new URLSearchParams();
    if (filters.q) params.set('q', filters.q);
    if (filters.search_in && filters.search_in !== 'title') params.set('search_in', filters.search_in);
    if (filters.cat) params.set('cat', filters.cat);
    for (const code of filters.subcat ?? []) params.append('subcat[]', code);
    if (filters.new) params.set('new', '1');
    if (filters.poster) params.set('poster', filters.poster);
    if (filters.tag) params.set('tag', filters.tag);
    if (filters.per_page && filters.per_page !== 50) params.set('per_page', String(filters.per_page));
    return params.size ? `${path}?${params}` : path;
}

export function formatSize(bytes: number) {
    if (!Number.isFinite(bytes) || bytes <= 0) return 'Unavailable';
    const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
    const exponent = Math.min(units.length - 1, Math.max(0, Math.floor(Math.log(bytes) / Math.log(1024))));
    return `${new Intl.NumberFormat(undefined, { maximumFractionDigits: exponent === 0 ? 0 : 1 }).format(bytes / 1024 ** exponent)} ${units[exponent]}`;
}

export function formatPosted(timestamp: string) {
    const date = new Date(timestamp);
    return Number.isNaN(date.getTime())
        ? 'Unknown'
        : new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(date);
}

const ageUnits = [
    { seconds: 31_536_000, suffix: 'y' },
    { seconds: 86_400, suffix: 'd' },
    { seconds: 3_600, suffix: 'h' },
    { seconds: 60, suffix: 'm' },
] as const;

export function formatAge(timestamp: string, now: number) {
    const age = Math.max(0, Math.floor((now - Date.parse(timestamp)) / 1000));
    if (Number.isNaN(age)) return 'Unknown';
    const unit = ageUnits.find(({ seconds }) => age >= seconds);
    return unit ? `${Math.floor(age / unit.seconds)}${unit.suffix}` : '<1m';
}

export function countLabel(count: number, noun: string) {
    return `${count.toLocaleString()} ${noun}${count === 1 ? '' : 's'}`;
}

let catalogEntry: { detail: string; url: string; historyLength: number; scrollTop: number } | undefined;

export function rememberCatalogVisit(detail: string, url: string, scrollTop: number) {
    catalogEntry = { detail, url, historyLength: window.history.length, scrollTop };
}

export function catalogReturn(detail: string) {
    if (
        typeof window !== 'undefined' &&
        catalogEntry?.detail === detail &&
        catalogEntry.historyLength === window.history.length
    ) {
        return catalogEntry.url;
    }
    return undefined;
}

export function takeCatalogScroll(url: string) {
    if (catalogEntry?.url !== url || catalogEntry.historyLength !== window.history.length) return undefined;
    const scrollTop = catalogEntry.scrollTop;
    catalogEntry = undefined;
    return scrollTop;
}
