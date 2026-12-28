import type { SpotRow } from './catalog';

export function CategoryBadge({ spot }: { spot: Pick<SpotRow, 'badge_label' | 'category_label' | 'category_code'> }) {
    const label = spot.badge_label || spot.category_label || 'Other';
    return (
        <span className="badge category-badge" data-category={spot.category_code} title={spot.category_label || label}>
            {label}
        </span>
    );
}
