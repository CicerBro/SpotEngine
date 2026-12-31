import { Link } from '@inertiajs/react';
import { ArrowLeft, Download, ExternalLink, ImageOff, Maximize2, ShieldCheck, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useDateTime } from '@/components/date-time';
import { useDialogLightDismiss } from '@/components/confirm-dialog';
import { PageHeader } from '@/components/page-header';
import { catalogReturn, catalogUrl, formatSize, type SpotRow } from '@/components/spots/catalog';
import { CategoryBadge } from '@/components/spots/category-badge';
import { SpotDescription, webHref, type DescriptionNode } from '@/components/spots/description';
import { AppLayout } from '@/layouts/app-layout';

interface Props {
    spot: SpotRow & {
        description: DescriptionNode[] | null;
        website: string | null;
        image_url: string;
        poster_key_id: string;
        verified: boolean;
        subcategory_labels: string[];
        enrichment_state: string;
    };
}

export default function SpotShow({ spot }: Props) {
    const formatDateTime = useDateTime();
    const website = webHref(spot.website);
    const hasDescription = Boolean(spot.description?.length);

    return (
        <AppLayout title={spot.title} className="spot-detail">
            <Link
                href={catalogReturn(spot.detail_url) ?? '/'}
                className="spot-back"
                onClick={(event) => {
                    if (event.button !== 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
                    if (catalogReturn(spot.detail_url)) {
                        event.preventDefault();
                        window.history.back();
                    }
                }}
            >
                <ArrowLeft size={16} aria-hidden="true" /> Back to spots
            </Link>
            <div className="spot-heading">
                <div className="spot-classification">
                    <CategoryBadge spot={spot} />
                    {spot.genre_label && <span className="muted">{spot.genre_label}</span>}
                    {spot.verified && (
                        <span className="verified">
                            <ShieldCheck size={15} aria-hidden="true" /> Verified
                        </span>
                    )}
                </div>
                <PageHeader
                    title={spot.title}
                    actions={
                        spot.nzb_url && (
                            <a className="btn btn-primary" href={spot.nzb_url}>
                                <Download size={17} aria-hidden="true" /> Download NZB
                            </a>
                        )
                    }
                />
            </div>

            <div className="spot-detail-grid">
                <section className="panel detail-media" aria-label="Spot information">
                    <SpotImage key={spot.id} src={spot.image_url} title={spot.title} />
                    <dl className="detail-meta">
                        <div>
                            <dt>Category</dt>
                            <dd>
                                {spot.category_code ? (
                                    <Link className="text-link" href={catalogUrl({ cat: spot.category_code })}>
                                        {spot.category_label || spot.category_code}
                                    </Link>
                                ) : (
                                    'Other'
                                )}
                            </dd>
                        </div>
                        <div>
                            <dt>Posted</dt>
                            <dd>
                                <time dateTime={spot.posted_at}>{formatDateTime(spot.posted_at)}</time>
                            </dd>
                        </div>
                        <div>
                            <dt>Size</dt>
                            <dd>{formatSize(spot.size)}</dd>
                        </div>
                        <div>
                            <dt>Spam reports</dt>
                            <dd>{spot.report_count}</dd>
                        </div>
                        <div>
                            <dt>Poster</dt>
                            <dd>
                                {spot.poster ? (
                                    <Link className="text-link" href={catalogUrl({ poster: spot.poster })}>
                                        {spot.poster}
                                    </Link>
                                ) : (
                                    'Unknown'
                                )}
                            </dd>
                        </div>
                        {spot.poster_key_id && (
                            <div>
                                <dt>Poster ID</dt>
                                <dd className="font-mono">{spot.poster_key_id}</dd>
                            </div>
                        )}
                        {spot.tag && (
                            <div>
                                <dt>Tag</dt>
                                <dd>
                                    <Link className="text-link" href={catalogUrl({ tag: spot.tag })}>
                                        {spot.tag}
                                    </Link>
                                </dd>
                            </div>
                        )}
                        {website && (
                            <div>
                                <dt>Website</dt>
                                <dd>
                                    <a
                                        className="detail-website text-link"
                                        href={website}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                    >
                                        {new URL(website).hostname}
                                        <ExternalLink size={13} aria-hidden="true" />
                                    </a>
                                </dd>
                            </div>
                        )}
                    </dl>
                </section>

                <div className="detail-description panel panel-body">
                    <h2>Description</h2>
                    {spot.subcategory_labels?.length > 0 && (
                        <ul className="detail-tags" aria-label="Spot attributes">
                            {spot.subcategory_labels.map((label, index) => (
                                <li className="detail-tag" key={`${label}:${index}`}>
                                    {label}
                                </li>
                            ))}
                        </ul>
                    )}
                    {hasDescription && spot.description ? (
                        <SpotDescription nodes={spot.description} />
                    ) : (
                        <p className="muted">
                            {spot.enrichment_state === 'pending' || spot.enrichment_state === 'retryable'
                                ? 'The description is still being retrieved.'
                                : 'No description available.'}
                        </p>
                    )}
                </div>
            </div>
        </AppLayout>
    );
}

function SpotImage({ src, title }: { src: string; title: string }) {
    const [failed, setFailed] = useState(false);
    const [loaded, setLoaded] = useState(false);
    const imgRef = useRef<HTMLImageElement>(null);
    const dialog = useRef<HTMLDialogElement>(null);

    useDialogLightDismiss(dialog);

    useEffect(() => {
        const img = imgRef.current;
        if (!img?.complete) return;
        if (img.naturalWidth > 0) {
            setLoaded(true);
        } else {
            setFailed(true);
        }
    }, [src]);

    if (failed || !src) {
        return (
            <div className="detail-image-empty">
                <ImageOff size={28} aria-hidden="true" />
                <span>No image available</span>
            </div>
        );
    }

    return (
        <>
            <button
                type="button"
                className="detail-image"
                aria-label="Enlarge spot image"
                disabled={!loaded}
                onClick={() => dialog.current?.showModal()}
            >
                <img
                    ref={imgRef}
                    src={src}
                    alt={title}
                    decoding="async"
                    fetchPriority="high"
                    onLoad={() => setLoaded(true)}
                    onError={() => setFailed(true)}
                />
                {loaded && (
                    <span className="detail-image-zoom">
                        <Maximize2 size={16} aria-hidden="true" />
                    </span>
                )}
            </button>
            <dialog
                ref={dialog}
                className="image-dialog"
                aria-label="Spot image"
                {...({ closedby: 'any' } as Record<string, unknown>)}
            >
                <img src={loaded ? src : undefined} alt={title} />
                <form method="dialog">
                    <button className="btn" type="submit" aria-label="Close image">
                        <X size={18} aria-hidden="true" />
                    </button>
                </form>
            </dialog>
        </>
    );
}
