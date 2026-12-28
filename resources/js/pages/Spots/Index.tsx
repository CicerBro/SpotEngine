import { Form, InfiniteScroll, router, usePage } from '@inertiajs/react';
import { CheckCheck } from 'lucide-react';
import { useEffect } from 'react';
import { PageHeader } from '@/components/page-header';
import {
    catalogUrl,
    catalogVisit,
    countLabel,
    takeCatalogVisit,
    type CategoryRoot,
    type Filters,
    type SpotRow,
} from '@/components/spots/catalog';
import { ActiveFilters, CatalogSearch, CatalogSidebar } from '@/components/spots/catalog-filters';
import { SpotTable } from '@/components/spots/spot-table';
import { AppLayout } from '@/layouts/app-layout';

interface Props {
    spots: { data: SpotRow[]; next_page_url: string | null; prev_page_url: string | null };
    filters: Filters;
    categories: CategoryRoot[];
    unread_count: number;
}

export default function SpotIndex({ spots, filters, categories, unread_count }: Props) {
    const { url, flash } = usePage();
    const category = categories.find(({ code }) => code === filters.cat);
    const filtered = Boolean(
        filters.cat || filters.q || filters.new || filters.poster || filters.tag || filters.subcat.length,
    );
    const title = filters.q || filters.poster || filters.tag ? 'Search results' : category?.name || 'Latest spots';
    const markRead = catalogUrl({ ...filters, new: false }, '/spots/mark-read');
    const loadedUnread = spots.data.filter(({ is_unread }) => is_unread).length;

    useEffect(() => {
        const visit = takeCatalogVisit(url);
        if (!visit) return;
        const { detail, scrollTop } = visit;
        const opened = spots.data.find((spot) => spot.detail_url === detail);
        if (opened?.is_unread) {
            const data = filters.new
                ? spots.data.filter((spot) => spot !== opened)
                : spots.data.map((spot) => (spot === opened ? { ...spot, is_unread: false } : spot));
            router.replace({
                preserveScroll: true,
                preserveState: true,
                props: (props) => ({ ...props, spots: { ...spots, data } }),
                onSuccess: () => router.reload({ only: ['unread_count'] }),
            });
        }

        // Inertia queues its history scroll restoration on the first frame.
        let frame = window.requestAnimationFrame(() => {
            frame = window.requestAnimationFrame(() => window.scrollTo(0, scrollTop));
        });
        return () => window.cancelAnimationFrame(frame);
    }, [url]);

    return (
        <AppLayout title={title}>
            <div className="catalog">
                <CatalogSidebar
                    key={`${filters.cat}:${filters.subcat.join(',')}`}
                    categories={categories}
                    filters={filters}
                    unreadCount={unread_count}
                />
                <div className="catalog-content">
                    <PageHeader
                        title={title}
                        actions={
                            <Form action={markRead} method="post" options={catalogVisit}>
                                {({ processing }) => (
                                    <button type="submit" className="btn" disabled={processing || unread_count === 0}>
                                        <CheckCheck size={17} aria-hidden="true" />
                                        Mark all read
                                    </button>
                                )}
                            </Form>
                        }
                    />
                    {typeof flash.success === 'string' && (
                        <p className="alert" role="status">
                            {flash.success}
                        </p>
                    )}
                    <CatalogSearch filters={filters} />
                    <ActiveFilters categories={categories} filters={filters} />
                    <section className="panel catalog-results" aria-label="Search results">
                        <div className="catalog-results-header">
                            <p aria-live="polite">{countLabel(spots.data.length, 'spot')} loaded</p>
                            {loadedUnread > 0 && (
                                <span>
                                    <i aria-hidden="true" /> {loadedUnread.toLocaleString()} unread
                                </span>
                            )}
                        </div>
                        <InfiniteScroll
                            key={url}
                            data="spots"
                            onlyNext
                            preserveUrl
                            buffer={220}
                            itemsElement="#spot-rows"
                            next={({ loading, fetch, hasMore }) => (
                                <div className="catalog-results-footer" aria-live="polite">
                                    {hasMore ? (
                                        <button type="button" className="btn" onClick={fetch} disabled={loading}>
                                            {loading ? 'Loading spots…' : 'Load more spots'}
                                        </button>
                                    ) : (
                                        spots.data.length > 0 && <span>All matching spots loaded</span>
                                    )}
                                </div>
                            )}
                        >
                            <SpotTable bodyId="spot-rows" spots={spots.data} filtered={filtered} catalog={url} />
                        </InfiniteScroll>
                    </section>
                </div>
            </div>
        </AppLayout>
    );
}
