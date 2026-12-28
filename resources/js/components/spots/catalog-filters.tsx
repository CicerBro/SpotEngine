import { Form, Link, router, type InertiaLinkProps } from '@inertiajs/react';
import {
    AppWindow,
    ChevronDown,
    Film,
    Gamepad2,
    Grid2X2,
    Headphones,
    Search,
    SlidersHorizontal,
    X,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { catalogUrl, catalogVisit, type CategoryRoot, type Filters } from './catalog';

const categoryIcons = { '01': Film, '02': Headphones, '03': Gamepad2, '04': AppWindow } as const;

export function FilterLink({ href, onClick, ...props }: InertiaLinkProps & { href: string }) {
    return (
        <Link
            {...props}
            href={href}
            onClick={(event) => {
                onClick?.(event);
                if (
                    event.defaultPrevented ||
                    event.button !== 0 ||
                    event.altKey ||
                    event.ctrlKey ||
                    event.metaKey ||
                    event.shiftKey
                ) {
                    return;
                }
                event.preventDefault();
                router.get(href, {}, catalogVisit);
            }}
        />
    );
}

export function CatalogSearch({ filters }: { filters: Filters }) {
    const [query, setQuery] = useState(filters.q);
    const [searchIn, setSearchIn] = useState(filters.search_in);
    const retained = new URLSearchParams(catalogUrl({ ...filters, q: '', search_in: 'title' }).split('?')[1]);

    useEffect(() => {
        setQuery(filters.q);
        setSearchIn(filters.search_in);
    }, [filters.q, filters.search_in]);

    return (
        <search>
            <Form method="get" action="/" className="catalog-search" options={catalogVisit}>
                {({ processing }) => (
                    <>
                        {[...retained.entries()].map(([key, value]) => (
                            <input type="hidden" name={key} value={value} key={`${key}:${value}`} />
                        ))}
                        <div className="query-field">
                            <Search size={17} aria-hidden="true" />
                            <input
                                className="field"
                                type="search"
                                name="q"
                                aria-label="Search spots"
                                placeholder="Search spots"
                                value={query}
                                onChange={(event) => setQuery(event.currentTarget.value)}
                                autoCorrect="off"
                                autoCapitalize="none"
                                spellCheck={false}
                                maxLength={512}
                            />
                        </div>
                        <select
                            className="field search-scope"
                            name="search_in"
                            value={searchIn}
                            onChange={(event) => setSearchIn(event.currentTarget.value as Filters['search_in'])}
                            aria-label="Search in"
                        >
                            <option value="title">Title</option>
                            <option value="description">Description</option>
                            <option value="both">Title and description</option>
                        </select>
                        <button className="btn btn-primary" type="submit" disabled={processing}>
                            Search
                        </button>
                    </>
                )}
            </Form>
        </search>
    );
}

interface SidebarProps {
    categories: CategoryRoot[];
    filters: Filters;
    unreadCount: number;
}

export function CatalogSidebar({ categories, filters, unreadCount }: SidebarProps) {
    const current = categories.find(({ code }) => code === filters.cat);
    const [selected, setSelected] = useState(filters.subcat);
    const [openGroups, setOpenGroups] = useState<string[]>(() =>
        current
            ? current.facets
                  .filter(
                      (facet, index) => index === 0 || facet.choices.some(({ code }) => filters.subcat.includes(code)),
                  )
                  .map(({ group }) => group)
            : [],
    );
    const changed =
        selected.length !== filters.subcat.length || selected.some((code) => !filters.subcat.includes(code));
    const [expanded, setExpanded] = useState(false);

    return (
        <aside className="catalog-sidebar panel" data-expanded={expanded}>
            <button
                className="catalog-mobile-toggle"
                type="button"
                aria-expanded={expanded}
                aria-controls="catalog-filters"
                onClick={() => setExpanded(!expanded)}
            >
                <SlidersHorizontal size={17} aria-hidden="true" />
                Categories and filters
                <ChevronDown size={16} aria-hidden="true" />
            </button>
            <div className="catalog-sidebar-body" id="catalog-filters">
                <nav aria-label="Categories" className="category-nav">
                    <h2 className="eyebrow">Categories</h2>
                    <FilterLink
                        href={catalogUrl({ ...filters, cat: '', subcat: [] })}
                        aria-current={filters.cat === '' ? 'page' : undefined}
                        className="category-link"
                    >
                        <Grid2X2 size={17} aria-hidden="true" />
                        All categories
                    </FilterLink>
                    {categories.map((root) => {
                        const Icon = categoryIcons[root.code as keyof typeof categoryIcons] ?? Grid2X2;
                        return (
                            <FilterLink
                                key={root.code}
                                href={catalogUrl({ ...filters, cat: root.code, subcat: [] })}
                                aria-current={filters.cat === root.code ? 'page' : undefined}
                                className="category-link"
                                data-category={root.code}
                            >
                                <Icon size={17} aria-hidden="true" />
                                {root.name}
                            </FilterLink>
                        );
                    })}
                </nav>
                <div className="catalog-unread">
                    <button
                        type="button"
                        role="switch"
                        aria-checked={filters.new}
                        className="unread-switch"
                        onClick={() => router.get(catalogUrl({ ...filters, new: !filters.new }), {}, catalogVisit)}
                    >
                        <span>Unread only</span>
                        <span className="unread-total">{unreadCount.toLocaleString()}</span>
                        <span className="switch-track" aria-hidden="true" />
                    </button>
                </div>
                {current && current.facets.length > 0 && (
                    <div className="catalog-facets">
                        <h2 className="eyebrow">Filter {current.name}</h2>
                        <p className="facet-help">Any choice within a group. All selected groups must match.</p>
                        {current.facets.map((facet) => {
                            const activeCount = facet.choices.filter(({ code }) => selected.includes(code)).length;
                            const isOpen = openGroups.includes(facet.group);
                            return (
                                <details
                                    key={facet.group}
                                    className="facet-group"
                                    open={isOpen}
                                    onToggle={(event) => {
                                        const nextOpen = event.currentTarget.open;
                                        setOpenGroups((prev) =>
                                            nextOpen
                                                ? prev.includes(facet.group)
                                                    ? prev
                                                    : [...prev, facet.group]
                                                : prev.filter((group) => group !== facet.group),
                                        );
                                    }}
                                >
                                    <summary>
                                        {facet.name}
                                        {activeCount > 0 && <span className="facet-count">{activeCount}</span>}
                                        <ChevronDown size={13} aria-hidden="true" />
                                    </summary>
                                    <fieldset>
                                        <legend className="sr-only">{facet.name}</legend>
                                        {facet.choices.map(({ code, name }) => (
                                            <label key={code} className="facet-choice">
                                                <input
                                                    type="checkbox"
                                                    checked={selected.includes(code)}
                                                    onChange={({ currentTarget }) =>
                                                        setSelected(
                                                            currentTarget.checked
                                                                ? [...selected, code]
                                                                : selected.filter((item) => item !== code),
                                                        )
                                                    }
                                                />
                                                {name}
                                            </label>
                                        ))}
                                    </fieldset>
                                </details>
                            );
                        })}
                        <button
                            type="button"
                            className="btn btn-primary facet-apply"
                            disabled={!changed}
                            onClick={() => router.get(catalogUrl({ ...filters, subcat: selected }), {}, catalogVisit)}
                        >
                            Apply filters
                        </button>
                    </div>
                )}
            </div>
        </aside>
    );
}

interface Chip {
    id: string;
    label: string;
    changes: Partial<Filters>;
}

export function ActiveFilters({ categories, filters }: Pick<SidebarProps, 'categories' | 'filters'>) {
    const category = categories.find(({ code }) => code === filters.cat);
    const choices = category?.facets.flatMap(({ choices }) => choices) ?? [];
    const scope =
        filters.search_in === 'both'
            ? 'Title and description'
            : filters.search_in === 'description'
              ? 'Description'
              : 'Title';
    const chips: Chip[] = [];
    if (filters.q) chips.push({ id: 'q', label: `${scope}: ${filters.q}`, changes: { q: '', search_in: 'title' } });
    if (category) chips.push({ id: 'category', label: category.name, changes: { cat: '', subcat: [] } });
    for (const code of filters.subcat) {
        chips.push({
            id: code,
            label: choices.find((choice) => choice.code === code)?.name ?? code,
            changes: { subcat: filters.subcat.filter((item) => item !== code) },
        });
    }
    if (filters.new) chips.push({ id: 'unread', label: 'Unread only', changes: { new: false } });
    if (filters.poster) chips.push({ id: 'poster', label: `Poster: ${filters.poster}`, changes: { poster: '' } });
    if (filters.tag) chips.push({ id: 'tag', label: `Tag: ${filters.tag}`, changes: { tag: '' } });
    if (!chips.length) return null;

    return (
        <div className="active-filters" aria-label="Applied filters">
            {chips.map(({ id, label, changes }) => (
                <FilterLink
                    key={id}
                    href={catalogUrl({ ...filters, ...changes })}
                    className="filter-chip"
                    aria-label={`Remove filter: ${label}`}
                >
                    <span>{label}</span>
                    <X size={13} aria-hidden="true" />
                </FilterLink>
            ))}
            {chips.length > 1 && (
                <FilterLink className="text-link" href="/">
                    Clear all
                </FilterLink>
            )}
        </div>
    );
}
