import { Link } from '@inertiajs/react';
import { Download, Flag, SearchX } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useDateTime } from '@/components/date-time';
import { formatAge, formatSize, rememberCatalogVisit, type SpotRow } from './catalog';
import { FilterLink } from './catalog-filters';
import { CategoryBadge } from './category-badge';

interface Preview {
    id: string;
    src: string;
    anchor: HTMLElement;
}

export function SpotTable({
    spots,
    bodyId,
    filtered,
    catalog,
}: {
    spots: SpotRow[];
    bodyId: string;
    filtered: boolean;
    catalog: string;
}) {
    const formatDateTime = useDateTime();
    const [preview, setPreview] = useState<Preview>();
    const timer = useRef<number | undefined>(undefined);
    const scrollBeforeDetail = useRef(0);
    const [now, setNow] = useState(() => Date.now());

    const hidePreview = useCallback(() => {
        window.clearTimeout(timer.current);
        setPreview(undefined);
    }, []);

    useEffect(() => {
        const refreshAge = window.setInterval(() => setNow(Date.now()), 60_000);
        function onEscape(event: KeyboardEvent) {
            if (event.key === 'Escape') hidePreview();
        }
        document.addEventListener('keydown', onEscape);
        document.addEventListener('scroll', hidePreview, true);
        return () => {
            window.clearTimeout(timer.current);
            window.clearInterval(refreshAge);
            document.removeEventListener('keydown', onEscape);
            document.removeEventListener('scroll', hidePreview, true);
        };
    }, [hidePreview]);

    function showPreview(spot: SpotRow, anchor: HTMLElement) {
        hidePreview();
        if (!spot.preview_url || !window.matchMedia('(hover: hover) and (min-width: 40rem)').matches) return;
        timer.current = window.setTimeout(() => {
            setPreview({ id: spot.id, src: spot.preview_url, anchor });
        }, 330);
    }

    return (
        <>
            <table className="table spot-table" aria-label="Spots" role="table">
                <thead role="rowgroup">
                    <tr role="row">
                        <th scope="col" role="columnheader" className="spot-col-cat">
                            Category
                        </th>
                        <th scope="col" role="columnheader">
                            Title
                        </th>
                        <th scope="col" role="columnheader" className="spot-col-genre">
                            Genre
                        </th>
                        <th scope="col" role="columnheader" className="spot-col-poster">
                            Poster
                        </th>
                        <th scope="col" role="columnheader" className="spot-col-age">
                            Age
                        </th>
                        <th scope="col" role="columnheader" className="spot-col-size">
                            Size
                        </th>
                        <th scope="col" role="columnheader" className="spot-col-download">
                            NZB
                        </th>
                    </tr>
                </thead>
                <tbody id={bodyId} role="rowgroup">
                    {spots.length === 0 && (
                        <tr className="empty-row" role="row">
                            <td colSpan={7} role="cell">
                                <div className="catalog-empty">
                                    <SearchX size={25} aria-hidden="true" />
                                    <h2>{filtered ? 'No matching spots' : 'No spots yet'}</h2>
                                    {filtered ? (
                                        <>
                                            <p>Try a different search or remove a filter.</p>
                                            <FilterLink className="btn" href="/">
                                                Clear filters
                                            </FilterLink>
                                        </>
                                    ) : (
                                        <p>Retrieved spots will appear here.</p>
                                    )}
                                </div>
                            </td>
                        </tr>
                    )}
                    {spots.map((spot) => (
                        <tr
                            key={spot.id}
                            className="spot-row"
                            data-category={spot.category_code}
                            data-erotica={spot.subcategories?.includes('01z03') || undefined}
                            role="row"
                        >
                            <td className="spot-cell-cat" role="cell">
                                <CategoryBadge spot={spot} />
                            </td>
                            <td className="spot-cell-title" role="cell">
                                <Link
                                    href={spot.detail_url}
                                    className="spot-title"
                                    data-unread={spot.is_unread}
                                    data-preview-anchor={preview?.id === spot.id ? 'true' : undefined}
                                    onPointerEnter={(event) => {
                                        if (event.pointerType === 'mouse') showPreview(spot, event.currentTarget);
                                    }}
                                    onPointerLeave={hidePreview}
                                    onFocus={(event) => showPreview(spot, event.currentTarget)}
                                    onBlur={hidePreview}
                                    onBefore={() => {
                                        scrollBeforeDetail.current = window.scrollY;
                                    }}
                                    onSuccess={() =>
                                        rememberCatalogVisit(spot.detail_url, catalog, scrollBeforeDetail.current)
                                    }
                                >
                                    {spot.is_unread && <span className="sr-only">Unread: </span>}
                                    <span className="spot-title-text">{spot.title}</span>
                                    {spot.report_count > 0 && (
                                        <span className="status-pill is-danger shrink-0" title="Spam reports">
                                            <Flag size={12} aria-hidden="true" />
                                            {spot.report_count}
                                            <span className="sr-only">
                                                {spot.report_count === 1 ? ' spam report' : ' spam reports'}
                                            </span>
                                        </span>
                                    )}
                                </Link>
                            </td>
                            <td className="spot-cell-genre" role="cell" title={spot.genre_label}>
                                {spot.genre_label || '–'}
                            </td>
                            <td className="spot-cell-poster" role="cell" title={spot.poster}>
                                {spot.poster || '–'}
                            </td>
                            <td className="spot-cell-age" role="cell">
                                <time
                                    dateTime={spot.posted_at}
                                    title={formatDateTime(spot.posted_at)}
                                    suppressHydrationWarning
                                >
                                    {formatAge(spot.posted_at, now)}
                                </time>
                            </td>
                            <td className="spot-cell-size" role="cell">
                                <span aria-label={formatSize(spot.size)}>
                                    {spot.size > 0 ? formatSize(spot.size) : '–'}
                                </span>
                            </td>
                            <td className="spot-cell-download" role="cell">
                                {spot.nzb_url && (
                                    <a
                                        className="icon-btn nzb-action"
                                        href={spot.nzb_url}
                                        aria-label={`Download NZB for ${spot.title}`}
                                        title="Download NZB"
                                    >
                                        <Download size={15} aria-hidden="true" />
                                    </a>
                                )}
                            </td>
                        </tr>
                    ))}
                </tbody>
            </table>
            {preview && <ImagePreview key={preview.src} preview={preview} />}
        </>
    );
}

function ImagePreview({ preview }: { preview: Preview }) {
    const [loaded, setLoaded] = useState(false);
    const popoverRef = useRef<HTMLDivElement>(null);
    const imgRef = useRef<HTMLImageElement>(null);

    const positionFallback = useCallback(() => {
        const popover = popoverRef.current;
        if (!popover || CSS.supports('position-area: block-end')) return;

        const bounds = preview.anchor.getBoundingClientRect();
        const width = popover.offsetWidth || 284;
        const height = popover.offsetHeight || 236;
        const left = Math.max(12, Math.min(window.innerWidth - width - 12, bounds.left + 20));
        const below = bounds.bottom + 6;
        const top = below + height <= window.innerHeight - 12 ? below : Math.max(12, bounds.top - height - 6);
        popover.style.left = `${left}px`;
        popover.style.top = `${top}px`;
    }, [preview.anchor]);

    useEffect(() => {
        const img = imgRef.current;
        if (img?.complete && img.naturalWidth > 0) {
            setLoaded(true);
        }
    }, [preview.src]);

    useEffect(() => {
        const popover = popoverRef.current;
        if (!popover || !loaded) return;

        const hasPopover = Object.hasOwn(HTMLElement.prototype, 'popover');
        if (hasPopover) {
            try {
                if (!popover.matches(':popover-open')) popover.showPopover();
            } catch {
                // Ignore if already open or unmounted.
            }
        }
        positionFallback();

        return () => {
            if (hasPopover) {
                try {
                    if (popover.matches(':popover-open')) popover.hidePopover();
                } catch {
                    // Ignore if already closed.
                }
            }
        };
    }, [loaded, positionFallback]);

    return (
        <div
            ref={popoverRef}
            className="spot-preview"
            {...({ popover: 'hint' } as Record<string, unknown>)}
            hidden={!loaded}
            aria-hidden="true"
        >
            <img ref={imgRef} src={preview.src} alt="" decoding="async" onLoad={() => setLoaded(true)} />
        </div>
    );
}
